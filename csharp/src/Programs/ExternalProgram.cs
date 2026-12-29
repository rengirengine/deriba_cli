using System.ComponentModel;
using System.Text;
using System.Text.RegularExpressions;

namespace Deribad.Programs;

/// <summary>
/// Runs external programs with a timeout, such as alert programs and sendmail.
///
/// A program can block indefinitely. For example, msmtp can block after the computer wakes and before the network is
/// available. Each later alert would then add another blocked program. This class kills the program after the timeout,
/// together with the processes that it started, because alert programs are often shell scripts that start curl or
/// mail.
///
/// The class waits only for the program itself. Background processes of a script that has exited, for example those
/// started with <c>&amp;</c>, continue to run.
/// </summary>
internal static partial class ExternalProgram
{
    // Only this many bytes of the output are kept for the error message. The rest is read and discarded, so that a
    // program with endless output cannot fill the memory.
    private const int KeptOutputBytes = 4096;

    private const int MaximumMessageCharacters = 300;

    // The number of the error "no such file or directory" on macOS and Linux.
    private const int FileNotFoundError = 2;

    // After the exit of the program, its output is read for at most this time. A background process of the program
    // can keep the pipe open, and the end of the output would then never arrive.
    private static readonly TimeSpan RemainingOutputTime = TimeSpan.FromMilliseconds(100);

    /// <summary>
    /// Runs the program with the file at <paramref name="inputPath"/> as its standard input. Returns null if the
    /// program exits with status 0 within the timeout, and an error message otherwise. The program receives the
    /// environment of the daemon and the additional variables in <paramref name="environment"/>.
    /// </summary>
    public static async Task<string?> RunAsync(
        string programPath,
        IReadOnlyList<string> arguments,
        string inputPath,
        TimeSpan timeout,
        IReadOnlyDictionary<string, string>? environment = null)
    {
        if (DescribeUnusableProgram(programPath) is string problem)
        {
            return $"the program {programPath} cannot start: {problem}";
        }

        ChildProcess process;

        try
        {
            process = ChildProcess.Start(programPath, arguments, inputPath, environment);
        }
        catch (Win32Exception error)
        {
            // The program itself exists, because this was checked before.
            string reason = error.NativeErrorCode == FileNotFoundError
                ? "the interpreter in its first line does not exist"
                : Text.DescribeError(error);

            return $"the program {programPath} cannot start: {reason}";
        }

        using (process)
        using (var reading = new CancellationTokenSource())
        {
            var keptOutput = new MemoryStream();
            Task readOutput = ReadOutputAsync(process.Output, keptOutput, reading.Token);

            int exitStatus;

            try
            {
                exitStatus = await process.ExitStatus.WaitAsync(timeout);
            }
            catch (TimeoutException)
            {
                process.Kill();
                await reading.CancelAsync();
                await readOutput;
                return $"the program {programPath} did not end within {DescribeTimeout(timeout)}";
            }

            reading.CancelAfter(RemainingOutputTime);
            await readOutput;

            return exitStatus == 0
                ? null
                : DescribeExitStatus(programPath, exitStatus, OutputStart(keptOutput.ToArray()));
        }
    }

    /// <summary>Formats a timeout for an error message, for example "60 s" or "300 ms".</summary>
    public static string DescribeTimeout(TimeSpan timeout)
    {
        return timeout.Milliseconds == 0 ? $"{timeout.TotalSeconds} s" : $"{timeout.TotalMilliseconds} ms";
    }

    /// <summary>
    /// Returns the path of a program, which is searched in the directories of PATH if it contains no slash. Returns
    /// null if the program does not exist.
    /// </summary>
    public static string? Find(string program)
    {
        IEnumerable<string> candidates = program.Contains('/')
            ? [program]
            : (Environment.GetEnvironmentVariable("PATH") ?? "")
                .Split(':', StringSplitOptions.RemoveEmptyEntries)
                .Select(directory => Path.Combine(directory, program));

        return candidates.FirstOrDefault(path => DescribeUnusableProgram(path) is null);
    }

    // Returns null if the program can be run.
    private static string? DescribeUnusableProgram(string programPath)
    {
        const UnixFileMode Executable =
            UnixFileMode.UserExecute | UnixFileMode.GroupExecute | UnixFileMode.OtherExecute;

        try
        {
            // This throws an exception if the file does not exist. The attributes of a link belong to its target.
            var file = new FileInfo(programPath);
            FileSystemInfo target = file.ResolveLinkTarget(returnFinalTarget: true) ?? file;
            bool isFile = !File.GetAttributes(target.FullName).HasFlag(FileAttributes.Directory);

            return isFile && (File.GetUnixFileMode(target.FullName) & Executable) != 0
                ? null
                : "it is not an executable file";
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return Text.DescribeError(error);
        }
    }

    private static async Task ReadOutputAsync(Stream output, MemoryStream keptOutput, CancellationToken cancellation)
    {
        byte[] buffer = new byte[KeptOutputBytes];

        try
        {
            while (await output.ReadAsync(buffer, cancellation) is > 0 and int count)
            {
                keptOutput.Write(buffer, 0, (int)Math.Min(count, KeptOutputBytes - keptOutput.Length));
            }
        }
        catch (Exception error) when (error is OperationCanceledException or IOException)
        {
            // The output that was read so far is sufficient.
        }
    }

    // Returns the start of the output for an error message. Control characters are replaced, because `deriba events`
    // prints the message on one line of the terminal.
    private static string OutputStart(byte[] output)
    {
        string text = ControlCharacters().Replace(Encoding.UTF8.GetString(output), " ").Trim();

        // The text must not end in the middle of a character that consists of two code units.
        int length = Math.Min(text.Length, MaximumMessageCharacters);
        return length < text.Length && char.IsHighSurrogate(text[length - 1]) ? text[..(length - 1)] : text[..length];
    }

    private static string DescribeExitStatus(string programPath, int exitStatus, string outputStart)
    {
        string description = $"the program {programPath} ended with the exit status {exitStatus}";
        return outputStart == "" ? description : $"{description} and printed \"{outputStart}\"";
    }

    [GeneratedRegex(@"\p{Cc}+")]
    private static partial Regex ControlCharacters();
}
