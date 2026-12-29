using System.Diagnostics;
using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class WorkerReloadTests : WorkerTestBase
{
    // The daemon must stop a blocked worker before `deriba start` kills the daemon after 20 seconds.
    [TestMethod]
    public async Task The_first_worker_has_one_time_limit_for_its_whole_start()
    {
        JsonObject description = InventedWorker.Result(new JsonObject
        {
            ["worker_version"] = "test",
            ["operating_system"] = "test",
            ["architecture"] = "test",
        });

        Program
            .Answers("worker.describe", InventedWorker.After(1_500, description))
            .Answers("configuration.load", InventedWorker.Silence);

        var startTime = Stopwatch.StartNew();
        Worker worker = await StartAsync(loadTimeoutMilliseconds: 3_000);

        WorkerException error =
            await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.WaitForConfigurationAsync());

        Assert.AreEqual(
            "the process that sends the pings did not respond to the request configuration.load within 3 s",
            error.Message);
        Assert.IsLessThan(4_000, startTime.ElapsedMilliseconds);
    }

    [TestMethod]
    public async Task A_reload_that_the_worker_refuses_returns_its_reason()
    {
        Program.AnswersReload(InventedWorker.After(500, InventedWorker.Refusal("line 1: unknown probe")));
        Worker worker = await StartAsync();
        await worker.WaitUntilMeasuringAsync();
        Task<LoadedConfiguration> reload = worker.ReloadAsync();
        LoadedConfiguration configuration = await worker.WaitForConfigurationAsync();
        Assert.AreEqual("the first content", configuration.Files["/test/config"]);

        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => reload);
        Assert.AreEqual("refused", error.Kind);
        Assert.AreEqual("line 1: unknown probe", error.Message);
        Assert.IsNull(worker.Problem);
    }

    // Otherwise, the worker could measure with the new configuration while the daemon uses the previous one.
    [TestMethod]
    public async Task A_reload_without_an_answer_replaces_the_worker()
    {
        Program.AnswersReload(InventedWorker.Silence);
        Worker worker = await StartAsync(loadTimeoutMilliseconds: 2_000);
        int processId = await worker.WaitUntilMeasuringAsync();
        Task<LoadedConfiguration> reload = worker.ReloadAsync();
        LoadedConfiguration configuration = await worker.WaitForConfigurationAsync();
        Assert.AreEqual("the first content", configuration.Files["/test/config"]);

        const string Message =
            "the process that sends the pings did not respond to the request configuration.load within 2 s";

        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => reload);
        Assert.AreEqual(Message, error.Message);
        RecorderEvent exited = await Events.NextAsync();
        Assert.AreEqual("did_not_answer", exited.Details!["reason"]!.GetValue<string>());
        Assert.AreEqual(Message, exited.Details["error_message"]!.GetValue<string>());
        await Waiting.UntilAsync(() => !IsRunning(processId));

        await worker.WaitUntilMeasuringAsync(processId);
        Assert.AreEqual("the first content", Program.LatestLoadedContent());
    }

    [TestMethod]
    public async Task A_reload_with_an_unreadable_answer_replaces_the_worker()
    {
        Program.AnswersReload(InventedWorker.Result(new JsonObject { ["targets"] = 1 }));
        Worker worker = await StartAsync();
        await worker.WaitUntilMeasuringAsync();
        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.ReloadAsync());
        Assert.AreEqual(WorkerException.MalformedResult, error.Kind);
        RecorderEvent exited = await Events.NextAsync();
        Assert.AreEqual("worker_exited", exited.Kind);
        Assert.AreEqual("answered_with_errors", exited.Details!["reason"]!.GetValue<string>());
        Assert.AreEqual(error.Message, exited.Details["error_message"]!.GetValue<string>());
    }

    // The coordinator requests the configuration when it restarts after a crash. The worker may already be measuring
    // with the new one.
    [TestMethod]
    public async Task A_reload_delays_the_answer_about_the_configuration()
    {
        Program.AnswersReload(InventedWorker.After(1_000, InventedWorker.Loaded("the second content")));
        Worker worker = await StartAsync();
        await worker.WaitUntilMeasuringAsync();
        Task<LoadedConfiguration> reload = worker.ReloadAsync();

        await Assert.ThrowsExactlyAsync<TimeoutException>(
            () => worker.WaitForConfigurationAsync(TimeSpan.FromMilliseconds(100), CancellationToken.None));

        LoadedConfiguration configuration = await worker.WaitForConfigurationAsync();
        Assert.AreEqual("the second content", configuration.Files["/test/config"]);
        Assert.AreSame(configuration, await reload);
    }

    [TestMethod]
    public async Task A_reload_is_refused_while_no_worker_runs()
    {
        const string Message = "the worker did not finish a minute";
        Worker worker = await StartAsync(firstPauseMilliseconds: 60_000);
        await worker.WaitUntilMeasuringAsync();
        worker.Replace(new WorkerFailure(WorkerFailureReason.DidNotMeasure, Message));
        await Waiting.UntilAsync(() => worker.Problem is not null);
        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => worker.ReloadAsync());
        Assert.AreEqual(Message, error.Message);
    }
}
