using System.Diagnostics;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class WorkerStopTests : WorkerTestBase
{
    [TestMethod]
    public async Task A_stop_waits_until_the_worker_has_saved_its_results()
    {
        string savedPath = PathOf("saved");
        var saved = InventedWorker.After(300, InventedWorker.Result(1));
        saved["writes_file"] = savedPath;
        Program.Answers("sampling.stop", saved);
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        worker.PrepareToStop();
        await worker.StopAsync();
        Assert.AreEqual("sampling.stop", Program.ReceivedOperations()[^1]);
        Assert.IsTrue(File.Exists(savedPath));
        await Waiting.UntilAsync(() => !IsRunning(processId));
        Events.AssertEmpty();
    }

    // The other services stop before this one, and they may be waiting for a response of the worker.
    [TestMethod]
    public async Task A_stop_ends_a_worker_that_hangs_after_3_seconds_and_answers_its_requests()
    {
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        SendSignal("STOP", processId);
        Task<string> waiting = worker.RequestAsync("wait");
        var stopTime = Stopwatch.StartNew();
        worker.PrepareToStop();
        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => waiting);
        Assert.AreEqual(WorkerException.Stopping, error.Kind);
        await worker.StopAsync();
        AssertStoppedAfter3Seconds(stopTime);
        await Waiting.UntilAsync(() => !IsRunning(processId));
        Events.AssertEmpty();
    }

    [TestMethod]
    public async Task A_stop_without_a_warning_also_ends_a_worker_that_hangs_after_3_seconds()
    {
        Program.Answers("sampling.stop", InventedWorker.Silence);
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        var stopTime = Stopwatch.StartNew();
        await worker.StopAsync();
        AssertStoppedAfter3Seconds(stopTime);
        await Waiting.UntilAsync(() => !IsRunning(processId));
    }

    // This occurs when a second daemon exits. Its worker can wait several seconds for the lock of the data directory.
    [TestMethod]
    public async Task A_stop_kills_a_worker_that_has_not_loaded_the_configuration()
    {
        Program.Answers("configuration.load", InventedWorker.Silence);
        Worker worker = await StartAsync();
        await Waiting.UntilAsync(() => Program.ReceivedOperations().Contains("configuration.load"));
        int processId = worker.ProcessId!.Value;
        var stopTime = Stopwatch.StartNew();
        await worker.StopAsync();
        Assert.IsLessThan(3_000, stopTime.ElapsedMilliseconds);
        await Waiting.UntilAsync(() => !IsRunning(processId));
    }

    // The service manager also sends its signal to the worker.
    [TestMethod]
    public async Task A_stop_does_not_have_an_event_about_the_exit_of_the_worker()
    {
        Worker worker = await StartAsync();
        int processId = await worker.WaitUntilMeasuringAsync();
        worker.PrepareToStop();
        SendSignal("KILL", processId);
        await Waiting.UntilAsync(() => worker.Problem is not null);
        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.RequestAsync("other"));
        Assert.AreEqual(WorkerException.Stopping, error.Kind);
        await worker.StopAsync();
        Events.AssertEmpty();
    }

    [TestMethod]
    public async Task The_first_start_of_a_recorder_fails_without_the_program()
    {
        Worker worker = await StartAsync(PathOf("missing"));
        Assert.Contains("missing does not exist", await FirstLoadErrorAsync(worker));

        string notExecutable = PathOf("text");
        await File.WriteAllTextAsync(notExecutable, "text");
        worker = await StartAsync(notExecutable);

        Assert.AreEqual(
            $"the program {notExecutable} cannot start: permission denied", await FirstLoadErrorAsync(worker));

        Events.AssertEmpty();
    }

    [TestMethod]
    public async Task The_first_start_of_a_recorder_fails_if_the_first_worker_exits()
    {
        Worker worker = await StartAsync(Program.Write(shellCommands: "exit 7"));

        Assert.AreEqual(
            "the process that sends the pings ended unexpectedly with the exit status 7 " +
            "(the recorder log may contain its output)",
            await FirstLoadErrorAsync(worker));

        await AssertNotReplacedAsync();
    }

    [TestMethod]
    public async Task The_first_start_of_a_recorder_fails_if_the_first_worker_refuses_the_configuration()
    {
        Program.Answers("configuration.load", InventedWorker.Refusal("line 1: unknown probe"));
        Worker worker = await StartAsync();
        Assert.AreEqual("line 1: unknown probe", await FirstLoadErrorAsync(worker));
        await AssertNotReplacedAsync();
        Assert.AreSequenceEqual(["worker.describe", "configuration.load"], Program.ReceivedOperations());
    }

    private static async Task<string> FirstLoadErrorAsync(Worker worker)
    {
        return (await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.WaitForConfigurationAsync())).Message;
    }

    private static void AssertStoppedAfter3Seconds(Stopwatch stopTime)
    {
        Assert.IsInRange(2_990, 4_800, stopTime.ElapsedMilliseconds);
    }

    // The pause before another worker would be one millisecond.
    private async Task AssertNotReplacedAsync()
    {
        await Task.Delay(200);
        Assert.AreEqual(1, Program.CountStarts());
        Events.AssertEmpty();
    }
}
