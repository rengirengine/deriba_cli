using System.Text.RegularExpressions;
using Deribad.Events;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class WorkerTests : WorkerTestBase
{
    private const string ExitedWithStatus7 =
        "the process that sends the pings ended unexpectedly with the exit status 7 " +
        "(the recorder log may contain its output)";

    [TestMethod]
    public async Task The_worker_describes_itself_and_loads_the_configuration_at_the_start()
    {
        Worker worker = await StartAsync();
        LoadedConfiguration configuration = await worker.WaitForConfigurationAsync();
        Assert.AreEqual("/test/config", configuration.ConfigurationPath);
        Assert.AreEqual("test", worker.Description!.WorkerVersion);
        Assert.IsNull(worker.Problem);

        Assert.AreSequenceEqual(["worker.describe", "configuration.load"], Program.ReceivedOperations());

        Assert.AreEqual(
            $$"""{"configuration_path":"{{PathOf("config")}}","default_data_directory":"{{TestDirectory}}"}""",
            Program.ReceivedRequests()[1]["arguments"]!.ToJsonString());
    }

    [TestMethod]
    public async Task A_request_without_an_answer_ends_with_an_error_and_a_late_answer_does_no_harm()
    {
        Program
            .Answers("late", InventedWorker.After(300, InventedWorker.Result(1)))
            .Answers("other", InventedWorker.Result(2));

        Worker worker = await StartAsync();
        await worker.WaitUntilMeasuringAsync();

        WorkerException error =
            await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.RequestAsync("late", 50));

        Assert.AreEqual(WorkerException.DidNotAnswer, error.Kind);
        Assert.AreEqual("2", await worker.RequestAsync("other"));
    }

    // The worker exits if a request is longer than 64 MiB.
    [TestMethod]
    public async Task A_request_that_the_worker_does_not_permit_is_not_sent()
    {
        Program.Answers("short", InventedWorker.Result(1));
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        string text = new('a', 64 * 1024 * 1024);

        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(
            () => worker.RequestAsync("long", text: text));

        Assert.AreEqual(WorkerException.RequestTooLarge, error.Kind);

        Assert.MatchesRegex(
            new Regex(
                @"^the request long has 671089\d\d bytes, although the process that sends the pings accepts at most " +
                "67108864 bytes$"),
            error.Message);

        Assert.AreEqual("1", await worker.RequestAsync("short"));
        Assert.AreEqual(processId, worker.ProcessId);
    }

    [TestMethod]
    public async Task A_worker_that_exits_ends_its_requests_has_an_event_and_is_replaced()
    {
        Program.Answers("exit", InventedWorker.Exit(3));
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        Task<string> waiting = worker.RequestAsync("wait");
        await Waiting.UntilAsync(() => Program.ReceivedOperations().Contains("wait"));

        const string Problem = "the process that sends the pings ended unexpectedly with the exit status 3 " +
            "(the recorder log may contain its output)";


        foreach (Task<string> request in new[] { worker.RequestAsync("exit"), waiting })
        {
            WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => request);
            Assert.AreEqual(WorkerException.Unavailable, error.Kind);
            Assert.AreEqual(Problem, error.Message);
        }

        RecorderEvent exited = await NextExitAsync("exited", 3, Problem);

        Assert.AreEqual(
            $"The recorder is not measuring at the moment, because {Problem}. The recorder starts this process again.",
            exited.Description);

        await worker.WaitUntilMeasuringAsync(processId);
    }

    // The worker does not read its requests, but the service must still respond.
    [TestMethod]
    public async Task A_worker_that_hangs_is_replaced()
    {
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        SendSignal("STOP", processId);
        string largeText = new('x', 200_000);
        await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.RequestAsync("large", 100, largeText));
        Task<string> waiting = worker.RequestAsync("wait");
        Assert.AreEqual("test", worker.Description!.WorkerVersion);

        worker.Replace(new WorkerFailure(WorkerFailureReason.DidNotAnswer, "the worker is no longer responding"));
        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => waiting);
        Assert.AreEqual(WorkerException.Unavailable, error.Kind);
        await NextExitAsync("did_not_answer", null, "the worker is no longer responding");
        await Waiting.UntilAsync(() => !IsRunning(processId));
        await worker.WaitUntilMeasuringAsync(processId);
    }

    [TestMethod]
    public async Task An_exit_is_noticed_even_if_the_worker_has_not_read_its_requests()
    {
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        SendSignal("STOP", processId);
        string largeText = new('x', 200_000);
        await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.RequestAsync("large", 100, largeText));
        SendSignal("KILL", processId);
        RecorderEvent exited = await Events.NextAsync();
        Assert.Contains(
            "because the process that sends the pings ended unexpectedly with the exit status 137",
            exited.Description);
    }

    // A program that the worker started can keep the pipe open after the exit of the worker.
    [TestMethod]
    public async Task An_exit_is_noticed_even_if_another_process_has_inherited_the_connection()
    {
        Worker worker = await StartAsync(Program.Write(shellCommands: "sleep 30 &"));
        SendSignal("KILL", await worker.WaitUntilMeasuringAsync());
        await NextExitAsync("exited", 137);
    }

    [TestMethod]
    public async Task Twenty_exits_have_one_event_for_each_problem_and_the_recorder_measures_in_the_end()
    {
        string program = Program.Write(
            shellCommands: "if [ \"$starts\" -gt 1 ] && [ \"$starts\" -le 21 ]; then exit 7; fi");

        Worker worker = await StartAsync(program);
        SendSignal("KILL", await worker.WaitUntilMeasuringAsync());
        await NextExitAsync("exited", 137);
        await NextExitAsync("exited", 7);
        Assert.AreEqual(ExitedWithStatus7, worker.Problem);
        Assert.IsNotNull(await worker.WaitForConfigurationAsync());

        await worker.WaitUntilMeasuringAsync();
        Assert.AreEqual(22, Program.CountStarts());
        Events.AssertEmpty();
        Assert.HasCount(19, Log.Entries);
    }

    [TestMethod]
    public async Task A_worker_is_not_replaced_twice()
    {
        Worker worker = await StartAsync(firstPauseMilliseconds: 60_000);
        await worker.WaitUntilMeasuringAsync();
        worker.Replace(new WorkerFailure(WorkerFailureReason.DidNotMeasure, "the first reason"));
        worker.Replace(new WorkerFailure(WorkerFailureReason.DidNotMeasure, "the second reason"));
        await NextExitAsync("did_not_measure", null, "the first reason");
        Assert.AreEqual("the first reason", worker.Problem);
        Events.AssertEmpty();
    }

    // The file on the disk may have changed since it was loaded.
    [TestMethod]
    public async Task A_worker_leaves_its_configuration_to_the_next_one()
    {
        Program.AnswersReload(InventedWorker.Loaded("the second content"));
        Worker worker = await StartAsync();

        foreach (string content in new[] { "the first content", "the second content" })
        {
            int processId = await worker.WaitUntilMeasuringAsync();
            SendSignal("KILL", processId);
            await worker.WaitUntilMeasuringAsync(processId);
            Assert.AreEqual(content, Program.LatestLoadedContent());

            LoadedConfiguration reloaded = await worker.ReloadAsync();
            Assert.AreEqual("the second content", reloaded.Files["/test/config"]);
        }
    }

    [TestMethod]
    public async Task A_worker_that_fails_while_it_loads_the_configuration_is_replaced()
    {
        const string InUse = "another recorder already uses the data directory";

        string refusingWorker = new InventedWorker(TestDirectory)
            .Answers("configuration.load", InventedWorker.Refusal(InUse))
            .Write("refusing_worker");

        // The second worker does not respond, and the third one returns an error.
        string program = Program.Write(shellCommands: $"""
            if [ "$starts" -eq 2 ]; then exec sleep 60; fi
            if [ "$starts" -eq 3 ]; then exec "{refusingWorker}"; fi
            """);

        Worker worker = await StartAsync(program, loadTimeoutMilliseconds: 3_000);
        SendSignal("KILL", await worker.WaitUntilMeasuringAsync());
        await NextExitAsync("exited", 137);

        await NextExitAsync(
            "did_not_answer",
            null,
            "the process that sends the pings did not respond to the request worker.describe within 3 s");

        RecorderEvent refused = await NextExitAsync("did_not_start", null, InUse);
        Assert.Contains($"because the process that sends the pings could not start: {InUse}.", refused.Description);
        await worker.WaitUntilMeasuringAsync();
    }

    [TestMethod]
    public async Task A_service_that_starts_again_after_a_crash_keeps_the_configuration()
    {
        string program = Program.Write();
        Worker worker = await StartAsync(program);
        await worker.WaitUntilMeasuringAsync();
        await worker.StopAsync();
        File.Delete(program);
        await worker.StartAsync(CancellationToken.None);

        LoadedConfiguration configuration = await worker.WaitForConfigurationAsync();
        Assert.AreEqual("the first content", configuration.Files["/test/config"]);
        Assert.AreEqual("test", worker.Description!.WorkerVersion);
        await NextExitAsync("did_not_start", null);

        Assert.StartsWith(
            $"the process that sends the pings could not start: the program {program} does not exist", worker.Problem);
    }

    // The next worker could not lock the data directory while the previous one runs.
    [TestMethod]
    public async Task A_crash_of_the_service_ends_the_worker()
    {
        var loadArguments = new LoadArguments { ConfigurationPath = "", DefaultDataDirectory = "" };

        var worker = new Worker(
            Program.Write(), loadArguments, _ => throw new InvalidOperationException("a crash"), Log);

        await worker.StartAsync(CancellationToken.None);
        await worker.WaitUntilMeasuringAsync();
        Task<string> waiting = worker.RequestAsync("wait");
        worker.Replace(new WorkerFailure(WorkerFailureReason.DidNotMeasure, "a problem"));
        await Assert.ThrowsExactlyAsync<InvalidOperationException>(() => worker.ExecuteTask!);
        await Assert.ThrowsExactlyAsync<WorkerException>(() => waiting);
        Assert.IsNull(worker.ProcessId);
    }

    private async Task<RecorderEvent> NextExitAsync(string reason, int? exitStatus, string? errorMessage = null)
    {
        RecorderEvent exited = await Events.NextAsync();
        Assert.AreEqual("worker_exited", exited.Kind);
        Assert.AreEqual(reason, exited.Details!["reason"]!.GetValue<string>());
        Assert.AreEqual(exitStatus, exited.Details["exit_status"]?.GetValue<int>());

        if (errorMessage is not null)
        {
            Assert.AreEqual(errorMessage, exited.Details["error_message"]!.GetValue<string>());
        }

        return exited;
    }
}
