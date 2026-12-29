using System.Diagnostics;
using System.Globalization;
using Deribad.Programs;
using Deribad.Tests.Support;

namespace Deribad.Tests.Programs;

[TestClass]
public sealed class ExternalProgramTests : DirectoryTest
{
    private const string NoInput = "/dev/null";

    // Every program in these tests ends much earlier, unless the test expects a timeout.
    private static readonly TimeSpan LongTimeout = TimeSpan.FromSeconds(20);

    [TestMethod]
    [DataRow("exit 4", "ended with the exit status 4", DisplayName = "no output")]
    [DataRow(
        "echo broken >&2; exit 3",
        "ended with the exit status 3 and printed \"broken\"",
        DisplayName = "standard error")]
    [DataRow("kill -TERM $$", "ended with the exit status 143", DisplayName = "a signal")]
    // The byte 0xFC is "ü" in ISO 8859-1 and is not valid UTF-8.
    [DataRow(
        @"printf 'Zeit\374berschreitung\n'; exit 3",
        "ended with the exit status 3 and printed \"Zeit\uFFFDberschreitung\"",
        DisplayName = "another encoding")]
    // In a terminal, these characters would change the color or start a new line.
    [DataRow(
        @"printf '\033[31mred\033[0m\r\n\tsecond line\n\a'; exit 7",
        "ended with the exit status 7 and printed \"[31mred [0m second line\"",
        DisplayName = "control characters")]
    public async Task A_failing_program_is_reported_with_its_exit_status_and_its_readable_output(
        string commands, string expectedDescription)
    {
        string program = WriteProgram("fails", $"#!/bin/sh\n{commands}\n");
        Assert.AreEqual($"the program {program} {expectedDescription}", await RunAsync(program));
    }

    [TestMethod]
    public async Task A_program_that_cannot_be_run_is_an_error()
    {
        string missing = PathOf("missing");
        Assert.AreEqual($"the program {missing} cannot start: no such file or directory", await RunAsync(missing));
        File.WriteAllText(PathOf("text"), "#!/bin/sh\n");

        foreach (string path in new[] { PathOf("text"), TestDirectory })
        {
            Assert.AreEqual($"the program {path} cannot start: it is not an executable file", await RunAsync(path));
        }
    }

    [TestMethod]
    public async Task A_script_with_a_missing_interpreter_is_not_reported_as_missing()
    {
        string program = WriteProgram("script", "#!/usr/bin/missing-interpreter\n");

        Assert.AreEqual(
            $"the program {program} cannot start: the interpreter in its first line does not exist",
            await RunAsync(program));
    }

    [TestMethod]
    public async Task A_long_output_is_cut_and_the_exit_status_after_it_is_still_read()
    {
        string program = WriteProgram("long-output", """
            #!/bin/sh
            line=0
            while [ "$line" -lt 5000 ]; do echo "line $line of a long output"; line=$((line + 1)); done
            exit 5
            """);

        string? message = await RunAsync(program);

        Assert.StartsWith(
            $"the program {program} ended with the exit status 5 and printed " +
            "\"line 0 of a long output line 1 of a long",
            message);

        // The path of the program is excluded, because its length depends on the computer.
        Assert.IsLessThan(400, message!.Length - program.Length);
    }

    // A program can exit before the class waits for its exit status.
    [TestMethod]
    public async Task Programs_that_exit_right_after_they_start_are_reported_as_finished()
    {
        string program = WriteProgram("quick", "#!/bin/sh\nexit 0\n");
        string?[] messages = await Task.WhenAll(Enumerable.Range(0, 20).Select(_ => RunAsync(program)));
        Assert.AreSequenceEqual(new string?[20], messages);
    }

    // The background process inherits the output of the script and keeps it open until it exits.
    [TestMethod]
    [DataRow("exit 0", null)]
    [DataRow("echo broken; exit 3", "ended with the exit status 3 and printed \"broken\"")]
    public async Task A_program_is_finished_when_it_exits_even_if_it_leaves_a_process_that_holds_its_output(
        string lastCommands, string? expectedDescription)
    {
        string program = WriteProgram("leaves-process", $"""
            #!/bin/sh
            sleep 30 &
            echo "$!" > "{PathOf("started")}"
            {lastCommands}
            """);

        var runningTime = Stopwatch.StartNew();
        string? message = await RunAsync(program);
        Assert.IsLessThan(TimeSpan.FromSeconds(10), runningTime.Elapsed);
        Assert.AreEqual(expectedDescription is null ? null : $"the program {program} {expectedDescription}", message);

        // The background process must still be running, because the program did not time out.
        int backgroundProcessId = ReadStartedProcessIds().Single();
        Assert.IsTrue(IsRunning(backgroundProcessId));
        SendSignal("KILL", backgroundProcessId);
    }

    // The scripts write their own process ID and the one of a process that they started. msmtp hangs like the first
    // script if a mail server does not respond.
    [TestMethod]
    [DataRow("sleep 30 & echo $$ $! > started", DisplayName = "a child process")]
    [DataRow("(sleep 30 & echo $$ $! > started)", DisplayName = "a process whose parent has exited")]
    // With this option, the shell starts each process in its own process group.
    [DataRow("set -m; sleep 30 & echo $$ $! > started", DisplayName = "a child process in another process group")]
    public async Task A_program_that_hangs_is_killed_after_the_timeout_with_the_processes_it_started(string commands)
    {
        string program = WriteProgram("hangs", $"""
            #!/bin/bash
            cd "{TestDirectory}"
            {commands}
            sleep 30
            """);

        var runningTime = Stopwatch.StartNew();
        string? message = await ExternalProgram.RunAsync(program, [], NoInput, TimeSpan.FromMilliseconds(1500));
        Assert.IsLessThan(TimeSpan.FromSeconds(10), runningTime.Elapsed);
        Assert.AreEqual($"the program {program} did not end within 1500 ms", message);

        int[] processIds = ReadStartedProcessIds();
        Assert.HasCount(2, processIds);
        await Waiting.UntilAsync(() => !processIds.Any(IsRunning));
    }

    [TestMethod]
    [DataRow(60_000, "60 s")]
    [DataRow(500, "500 ms")]
    public void A_timeout_is_formatted_in_seconds_if_it_consists_of_whole_seconds(int milliseconds, string text)
    {
        Assert.AreEqual(text, ExternalProgram.DescribeTimeout(TimeSpan.FromMilliseconds(milliseconds)));
    }

    private static Task<string?> RunAsync(string program)
    {
        return ExternalProgram.RunAsync(program, [], NoInput, LongTimeout);
    }

    private int[] ReadStartedProcessIds()
    {
        return
        [
            .. File.ReadAllText(PathOf("started")).Split().Where(word => word != "")
                .Select(word => int.Parse(word, CultureInfo.InvariantCulture)),
        ];
    }
}
