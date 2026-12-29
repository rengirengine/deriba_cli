using System.ComponentModel;
using System.Globalization;
using System.Runtime.InteropServices;
using Deribad.Programs;
using Deribad.Tests.Support;

namespace Deribad.Tests.Programs;

[TestClass]
public sealed partial class ChildProcessTests : DirectoryTest
{
    private readonly List<ChildProcess> startedProcesses = [];

    [TestCleanup]
    public void EndProcesses()
    {
        foreach (ChildProcess process in startedProcesses)
        {
            if (!process.ExitStatus.IsCompleted)
            {
                process.Kill();
            }

            process.Dispose();
        }
    }

    [TestMethod]
    [DataRow("exit 0", 0)]
    [DataRow("exit 3", 3)]
    [DataRow("exit 255", 255)]
    [DataRow("kill -TERM $$", 128 + 15)]
    [DataRow("kill -KILL $$", 128 + 9)]
    public async Task The_exit_status_is_the_same_as_in_a_shell(string shellCommands, int expectedStatus)
    {
        Assert.AreEqual(expectedStatus, await ReadExitStatusAsync(StartScript(shellCommands)));
    }

    // Ctrl-C in the terminal of the daemon must not reach the program, and a signal can be sent to all its processes.
    [TestMethod]
    public async Task A_program_runs_in_its_own_session_and_process_group()
    {
        ChildProcess process = StartScript("ps -o pgid= -p $$; read line");
        using var output = new StreamReader(process.Output);
        string? processGroup = await output.ReadLineAsync().WaitAsync(Waiting.Limit);
        Assert.AreEqual(process.Id, int.Parse(processGroup!, CultureInfo.InvariantCulture));
        Assert.AreEqual(process.Id, ReadSession(process.Id));
        Assert.AreNotEqual(ReadSession(Environment.ProcessId), ReadSession(process.Id));
    }

    [TestMethod]
    public async Task A_script_without_a_first_line_that_names_its_shell_runs_in_the_shell()
    {
        string script = WriteProgram("script", "echo \"$0: $1, $2\"\nexit 4\n");
        ChildProcess process = Start(script, ["one word", "$HOME"]);
        Assert.AreEqual($"{script}: one word, $HOME\n", await ReadOutputAsync(process));
        Assert.AreEqual(4, await ReadExitStatusAsync(process));
    }

    [TestMethod]
    public void A_missing_program_cannot_be_started()
    {
        Win32Exception error = Assert.ThrowsExactly<Win32Exception>(() => Start(PathOf("missing"), []));
        Assert.AreEqual("no such file or directory", Text.DescribeError(error));
    }

    [TestMethod]
    public void A_file_that_is_not_executable_and_a_directory_cannot_be_started()
    {
        File.WriteAllText(PathOf("text"), "exit 0\n");

        foreach (string path in new[] { PathOf("text"), TestDirectory })
        {
            Win32Exception error = Assert.ThrowsExactly<Win32Exception>(() => Start(path, []));
            Assert.AreEqual("permission denied", Text.DescribeError(error));
        }
    }

    [TestMethod]
    public async Task A_program_receives_the_environment_of_the_daemon_and_the_additional_variables()
    {
        var environment = new Dictionary<string, string> { ["HOME"] = "/changed", ["DERIBA_TEXT"] = "ü = \"1\"" };
        ChildProcess process = StartScript("echo \"$PATH\"; echo \"$HOME\"; echo \"$DERIBA_TEXT\"", null, environment);

        Assert.AreEqual(
            $"{Environment.GetEnvironmentVariable("PATH")}\n/changed\nü = \"1\"\n", await ReadOutputAsync(process));
    }

    [TestMethod]
    public async Task With_an_input_file_the_program_reads_it_and_the_output_contains_the_errors()
    {
        File.WriteAllText(PathOf("message"), "the message\n");
        ChildProcess process = StartScript("cat; echo problem >&2", PathOf("message"));
        Assert.AreEqual("the message\nproblem\n", await ReadOutputAsync(process));
        Assert.ThrowsExactly<InvalidOperationException>(() => process.Input);
    }

    [TestMethod]
    public async Task Without_an_input_file_the_program_is_connected_to_the_daemon()
    {
        ChildProcess process = StartScript("exec cat");
        process.Input.Write("a request"u8);
        byte[] answer = new byte[9];
        await process.Output.ReadExactlyAsync(answer).AsTask().WaitAsync(Waiting.Limit);
        Assert.AreSequenceEqual("a request"u8.ToArray(), answer);
        process.Dispose();
        Assert.AreEqual(0, await ReadExitStatusAsync(process));
    }

    // The input of a program would remain open if a later program had inherited the pipe.
    [TestMethod]
    public async Task A_program_does_not_inherit_the_pipes_of_the_others()
    {
        ChildProcess reading = StartScript("exec cat");
        ChildProcess other = StartScript("exec sleep 30");
        reading.Input.Close();
        Assert.AreEqual(0, await ReadExitStatusAsync(reading));
        Assert.IsFalse(other.ExitStatus.IsCompleted);
    }

    // An alert script must send its message even if the daemon stops meanwhile.
    [TestMethod]
    public async Task A_program_continues_when_it_prints_after_the_daemon_has_closed_its_output()
    {
        ChildProcess process = StartScript($"read line; echo progress; touch '{PathOf("message-sent")}'");
        process.Dispose();
        await ReadExitStatusAsync(process);
        Assert.IsTrue(File.Exists(PathOf("message-sent")));
    }

    [TestMethod]
    public async Task Kill_ends_the_program_and_the_processes_that_it_started()
    {
        // The parent of the second process has exited, so only the process group connects it with the program.
        ChildProcess process = StartScript("""
            sleep 30 &
            echo $!
            (sleep 30 & echo $!)
            wait
            """);

        int[] processIds = await ReadNumbersAsync(process, 2);
        process.Kill();
        Assert.AreEqual(128 + 9, await ReadExitStatusAsync(process));
        await Waiting.UntilAsync(() => !processIds.Any(IsRunning));
    }

    [TestMethod]
    public async Task Kill_ends_processes_that_have_left_the_process_group()
    {
        // With `set -m`, a background process of Bash has its own process group.
        ChildProcess process = Start(WriteProgram("script", """
            #!/bin/bash
            set -m
            sleep 30 &
            echo $!
            ps -o pgid= -p $!
            wait
            """));

        int[] numbers = await ReadNumbersAsync(process, 2);
        Assert.AreEqual(numbers[0], numbers[1]);
        process.Kill();
        Assert.AreEqual(128 + 9, await ReadExitStatusAsync(process));
        await Waiting.UntilAsync(() => !IsRunning(numbers[0]));
    }

    [TestMethod]
    public async Task Kill_ends_the_background_processes_of_a_program_that_has_exited()
    {
        ChildProcess process = StartScript("sleep 30 > /dev/null 2>&1 & echo $!");
        int[] processIds = await ReadNumbersAsync(process, 1);
        Assert.AreEqual(0, await ReadExitStatusAsync(process));
        Assert.IsTrue(IsRunning(processIds[0]));
        process.Kill();
        await Waiting.UntilAsync(() => !IsRunning(processIds[0]));
    }

    // On macOS, a suspended child process would block the class Process of .NET.
    [TestMethod]
    public async Task A_suspended_program_blocks_neither_the_start_nor_the_end_of_others()
    {
        ChildProcess suspended = StartScript("exec sleep 30");
        SendSignal("STOP", suspended.Id);

        for (int attempt = 1; attempt <= 2; attempt++)
        {
            Assert.StartsWith("T", await ReadOutputAsync(StartScript($"ps -o state= -p {suspended.Id}")));
            ChildProcess other = StartScript("sleep 30 & echo $!; wait");
            int[] processIds = await ReadNumbersAsync(other, 1);
            await Task.Run(other.Kill).WaitAsync(Waiting.Limit);
            Assert.AreEqual(128 + 9, await ReadExitStatusAsync(other));
            await Waiting.UntilAsync(() => !IsRunning(processIds[0]));
        }

        Assert.IsFalse(suspended.ExitStatus.IsCompleted);
        await Task.Run(suspended.Kill).WaitAsync(Waiting.Limit);
        Assert.AreEqual(128 + 9, await ReadExitStatusAsync(suspended));
    }

    [LibraryImport("libc", EntryPoint = "getsid")]
    private static partial int ReadSession(int processId);

    private static Task<int> ReadExitStatusAsync(ChildProcess process)
    {
        return process.ExitStatus.WaitAsync(Waiting.Limit);
    }

    // Reads until the program and all its processes have closed the output.
    private static async Task<string> ReadOutputAsync(ChildProcess process)
    {
        using var output = new StreamReader(process.Output);
        return await output.ReadToEndAsync().WaitAsync(Waiting.Limit);
    }

    // Reads lines that each contain a number. The reader is not disposed, because this would close the output.
    private static async Task<int[]> ReadNumbersAsync(ChildProcess process, int count)
    {
        var output = new StreamReader(process.Output);
        int[] numbers = new int[count];

        for (int index = 0; index < count; index++)
        {
            string? line = await output.ReadLineAsync().WaitAsync(Waiting.Limit);
            numbers[index] = int.Parse(line!, CultureInfo.InvariantCulture);
        }

        return numbers;
    }

    private ChildProcess StartScript(
        string shellCommands, string? inputPath = null, IReadOnlyDictionary<string, string>? environment = null)
    {
        return Start("/bin/sh", ["-c", shellCommands], inputPath, environment);
    }

    private ChildProcess Start(
        string path,
        IReadOnlyList<string>? arguments = null,
        string? inputPath = null,
        IReadOnlyDictionary<string, string>? environment = null)
    {
        var process = ChildProcess.Start(path, arguments ?? [], inputPath, environment);
        startedProcesses.Add(process);
        return process;
    }
}
