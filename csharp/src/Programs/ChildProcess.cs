using System.Collections;
using System.Collections.Concurrent;
using System.ComponentModel;
using System.Diagnostics;
using System.IO.Pipes;
using System.Runtime.InteropServices;

namespace Deribad.Programs;

/// <summary>
/// A program that the daemon started in its own session, connected to the daemon with pipes.
///
/// The daemon does not start programs with <see cref="Process"/> of .NET for two reasons:
/// <list type="bullet">
/// <item>On macOS, a suspended program would block the daemon. When .NET asks for the child processes that have exited,
/// macOS also returns suspended ones. .NET then asks again without end, and holds a lock that is required to start and
/// to kill programs.</item>
/// <item><see cref="Process"/> cannot start a program in its own session. Ctrl-C in the terminal of
/// <c>deriba start --foreground</c> would also reach the worker, and a signal could not be sent to all processes of an
/// alert script.</item>
/// </list>
/// </summary>
internal sealed partial class ChildProcess : IDisposable
{
    // The error numbers and signal numbers are the same on macOS and Linux.
    private const int ErrorInterrupted = 4;
    private const int ErrorNotExecutable = 8;
    private const int SignalKill = 9;

    private const int StandardInput = 0;
    private const int StandardOutput = 1;
    private const int StandardError = 2;

    // Flags of posix_spawn.
    private const short CreateSessionOnMacOS = 0x0400;
    private const short CreateSessionOnLinux = 0x80;
    private const short CloseOtherFilesOnMacOS = 0x4000;

    // The size of the buffers for the structures of posix_spawn, as a number of 8-byte integers. The largest one has
    // 336 bytes on Linux. On macOS, the structures are pointers.
    private const int StructureLength = 64;

    // The IDs of the programs for which Kill has begun and has not finished.
    private static readonly ConcurrentDictionary<int, bool> UnfinishedKills = [];

    private readonly AnonymousPipeServerStream? input;
    private readonly AnonymousPipeServerStream output;

    private ChildProcess(int id, AnonymousPipeServerStream? input, AnonymousPipeServerStream output)
    {
        Id = id;
        this.input = input;
        this.output = output;
        // The thread waits for the whole running time of the program, so it does not belong to the thread pool.
        ExitStatus = Task.Factory.StartNew(
            WaitForExit, CancellationToken.None, TaskCreationOptions.LongRunning, TaskScheduler.Default);
    }

    public int Id { get; }

    /// <summary>
    /// The exit status as in a shell. If a signal ended the program, it is 128 plus the number of the signal.
    /// </summary>
    public Task<int> ExitStatus { get; }

    /// <summary>The standard input of the program. It is available only without an input file.</summary>
    public Stream Input => input ?? throw new InvalidOperationException("the program reads a file");

    /// <summary>The standard output of the program.</summary>
    public Stream Output => output;

    /// <summary>
    /// Starts a program. It receives the environment of the daemon and the variables in
    /// <paramref name="environment"/>. Throws a <see cref="Win32Exception"/> if this is impossible.
    ///
    /// Without <paramref name="inputPath"/>, the standard input is connected to the daemon, and the standard error goes
    /// to the one of the daemon, which is the daemon log. With it, the program reads the file, and its standard error is
    /// added to its standard output.
    ///
    /// The program inherits from the daemon that the signal SIGPIPE is ignored. An alert script therefore continues when
    /// it prints a line after the daemon has stopped.
    /// </summary>
    public static ChildProcess Start(
        string programPath,
        IReadOnlyList<string> arguments,
        string? inputPath = null,
        IReadOnlyDictionary<string, string>? environment = null)
    {
        AnonymousPipeServerStream? input = null;
        AnonymousPipeServerStream? output = null;

        try
        {
            if (inputPath is null)
            {
                input = new AnonymousPipeServerStream(PipeDirection.Out);
            }

            output = new AnonymousPipeServerStream(PipeDirection.In);
            int id = Spawn(programPath, arguments, JoinEnvironment(environment), inputPath, input, output);
            return new ChildProcess(id, input, output);
        }
        catch (Exception error)
        {
            input?.Dispose();
            output?.Dispose();

            if (error is IOException)
            {
                // A pipe cannot be created, for example because the daemon has too many open files.
                throw new Win32Exception(error.HResult);
            }

            throw;
        }
        finally
        {
            // The end of the output is reached only after all copies of the other end of the pipe are closed.
            input?.DisposeLocalCopyOfClientHandle();
            output?.DisposeLocalCopyOfClientHandle();
        }
    }

    /// <summary>
    /// Sends SIGKILL to the programs for which <see cref="Kill"/> has begun and has not finished. The daemon calls this
    /// before it exits. .NET suspends a program before it kills it, so the program would otherwise stay suspended
    /// forever. A suspended worker keeps the lock of the data directory, and the recorder could not start again.
    /// </summary>
    public static void FinishKills()
    {
        foreach (int id in UnfinishedKills.Keys)
        {
            _ = SendSignal(-id, SignalKill);
        }
    }

    /// <summary>
    /// Sends SIGKILL to the program and to all processes that it started. Some of them may have left its session, and
    /// others may have lost their parent process. The first group is found through the parent process IDs, and the second
    /// one through the process group.
    ///
    /// Inside the App Sandbox of macOS, a process cannot read the parent process IDs of others. Processes that have left
    /// the session continue to run there.
    /// </summary>
    public void Kill()
    {
        UnfinishedKills[Id] = true;

        if (!ExitStatus.IsCompleted)
        {
            try
            {
                using Process process = Process.GetProcessById(Id);
                process.Kill(entireProcessTree: true);
            }
            catch (Exception error)
                when (error is ArgumentException or InvalidOperationException or Win32Exception or AggregateException)
            {
                // The program has already exited, or one of its processes belongs to another user.
            }
        }

        // The negative number selects the process group.
        _ = SendSignal(-Id, SignalKill);
        _ = UnfinishedKills.TryRemove(Id, out _);
    }

    /// <summary>Closes the pipes. The program continues to run.</summary>
    public void Dispose()
    {
        input?.Dispose();
        output.Dispose();
    }

    private static string?[] JoinEnvironment(IReadOnlyDictionary<string, string>? additionalVariables)
    {
        var variables = new Dictionary<string, string>();

        foreach (DictionaryEntry variable in Environment.GetEnvironmentVariables())
        {
            variables[(string)variable.Key] = (string?)variable.Value ?? "";
        }

        foreach ((string name, string value) in additionalVariables ?? new Dictionary<string, string>())
        {
            variables[name] = value;
        }

        // The lists of posix_spawn end with a null pointer.
        return [.. variables.Select(variable => $"{variable.Key}={variable.Value}"), null];
    }

    // Returns the process ID.
    private static int Spawn(
        string programPath,
        IReadOnlyList<string> arguments,
        string?[] variables,
        string? inputPath,
        AnonymousPipeServerStream? input,
        AnonymousPipeServerStream output)
    {
        var inputDescriptor = (int?)input?.ClientSafePipeHandle.DangerousGetHandle();
        var outputDescriptor = (int)output.ClientSafePipeHandle.DangerousGetHandle();

        int error = Spawn(
            out int id,
            programPath,
            [programPath, .. arguments, null],
            variables,
            inputPath,
            inputDescriptor,
            outputDescriptor);

        if (error == ErrorNotExecutable)
        {
            // A shell also runs a script without a first line such as #!/bin/sh.
            error = Spawn(
                out id,
                "/bin/sh",
                ["/bin/sh", programPath, .. arguments, null],
                variables,
                inputPath,
                inputDescriptor,
                outputDescriptor);
        }

        return error == 0 ? id : throw new Win32Exception(error);
    }

    // Returns an error number, or 0 after a successful start.
    private static unsafe int Spawn(
        out int id,
        string path,
        string?[] arguments,
        string?[] variables,
        string? inputPath,
        int? inputDescriptor,
        int outputDescriptor)
    {
        long* actions = stackalloc long[StructureLength];
        long* attributes = stackalloc long[StructureLength];
        _ = InitializeActions(actions);
        _ = InitializeAttributes(attributes);

        try
        {
            _ = inputPath is null
                ? AddCopy(actions, inputDescriptor!.Value, StandardInput)
                : AddOpen(actions, StandardInput, inputPath, 0, 0);

            _ = AddCopy(actions, outputDescriptor, StandardOutput);
            _ = AddCopy(actions, inputPath is null ? StandardError : StandardOutput, StandardError);

            const short FlagsOnMacOS = CreateSessionOnMacOS | CloseOtherFilesOnMacOS;
            _ = SetFlags(attributes, OperatingSystem.IsMacOS() ? FlagsOnMacOS : CreateSessionOnLinux);

            return Spawn(out id, path, actions, attributes, arguments, variables);
        }
        finally
        {
            _ = DestroyActions(actions);
            _ = DestroyAttributes(attributes);
        }
    }

    private int WaitForExit()
    {
        int status;

        while (WaitForProcess(Id, out status, 0) == -1)
        {
            if (Marshal.GetLastPInvokeError() != ErrorInterrupted)
            {
                throw new Win32Exception(Marshal.GetLastPInvokeError());
            }
        }

        // The lower 7 bits contain the signal that ended the program, and the second byte contains the exit status.
        int signal = status & 0x7f;
        return signal == 0 ? (status >> 8) & 0xff : 128 + signal;
    }

    [LibraryImport("libc", EntryPoint = "posix_spawn", StringMarshalling = StringMarshalling.Utf8)]
    private static unsafe partial int Spawn(
        out int id, string path, long* actions, long* attributes, string?[] arguments, string?[] variables);

    [LibraryImport("libc", EntryPoint = "posix_spawn_file_actions_init")]
    private static unsafe partial int InitializeActions(long* actions);

    [LibraryImport("libc", EntryPoint = "posix_spawn_file_actions_destroy")]
    private static unsafe partial int DestroyActions(long* actions);

    [LibraryImport("libc", EntryPoint = "posix_spawn_file_actions_adddup2")]
    private static unsafe partial int AddCopy(long* actions, int source, int destination);

    [LibraryImport(
        "libc", EntryPoint = "posix_spawn_file_actions_addopen", StringMarshalling = StringMarshalling.Utf8)]
    private static unsafe partial int AddOpen(long* actions, int descriptor, string path, int flags, ushort mode);

    [LibraryImport("libc", EntryPoint = "posix_spawnattr_init")]
    private static unsafe partial int InitializeAttributes(long* attributes);

    [LibraryImport("libc", EntryPoint = "posix_spawnattr_destroy")]
    private static unsafe partial int DestroyAttributes(long* attributes);

    [LibraryImport("libc", EntryPoint = "posix_spawnattr_setflags")]
    private static unsafe partial int SetFlags(long* attributes, short flags);

    [LibraryImport("libc", EntryPoint = "waitpid", SetLastError = true)]
    private static partial int WaitForProcess(int id, out int status, int options);

    [LibraryImport("libc", EntryPoint = "kill")]
    private static partial int SendSignal(int processId, int signal);
}
