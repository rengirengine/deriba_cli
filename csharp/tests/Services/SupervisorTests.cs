using System.Collections.Concurrent;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

/// <summary>
/// Supervises three invented services. The log names a service by its type, so each one has its own type.
/// </summary>
[TestClass]
public sealed class SupervisorTests : IDisposable
{
    private readonly ConcurrentQueue<string> journal = new();
    private readonly TestLog log = new();
    private readonly CancellationTokenSource stopRequest = new();
    private readonly First first;
    private readonly Second second;
    private readonly Third third;
    private readonly Supervisor supervisor;

    public SupervisorTests()
    {
        first = new First(journal);
        second = new Second(journal);
        third = new Third(journal);
        supervisor = new Supervisor([first, second, third], log);
    }

    public void Dispose()
    {
        stopRequest.Dispose();
        first.Dispose();
        second.Dispose();
        third.Dispose();
    }

    [TestMethod]
    public async Task The_services_start_in_order_and_stop_in_the_reverse_order()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);
        await stopRequest.CancelAsync();
        Assert.IsTrue(await running);
        await supervisor.StopAsync();

        Assert.AreSequenceEqual(
            ["First starts", "Second starts", "Third starts", "Third stops", "Second stops", "First stops"], journal);

        Assert.IsEmpty(log.Entries);
    }

    [TestMethod]
    public async Task A_crash_restarts_the_failed_service_and_all_later_ones_in_order()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);
        Task firstRun = first.ExecuteTask!;
        journal.Clear();
        second.Crash();
        await Waiting.UntilAsync(() => journal.Count == 3);
        Assert.AreSequenceEqual(["Third stops", "Second starts", "Third starts"], journal);

        // The first service continues its run, so it keeps its state.
        Assert.AreSame(firstRun, first.ExecuteTask);
        Assert.IsFalse(firstRun.IsCompleted);
        Assert.AreSequenceEqual(["[error] The service Second ended because of an internal error."], log.Entries);
        await StopAsync(running);
    }

    // The crash of a service also ends the services that wait for its answer.
    [TestMethod]
    public async Task The_first_of_several_crashed_services_counts_as_the_cause()
    {
        await supervisor.StartAsync(CancellationToken.None);
        third.Crash();
        second.Crash();
        await Waiting.UntilAsync(() => second.ExecuteTask!.IsCompleted && third.ExecuteTask!.IsCompleted);
        journal.Clear();

        Task<bool> running = supervisor.RunAsync(stopRequest.Token);
        await Waiting.UntilAsync(() => journal.Count == 2);
        Assert.AreSequenceEqual(["Second starts", "Third starts"], journal);
        Assert.AreSequenceEqual(["[error] The service Second ended because of an internal error."], log.Entries);
        await StopAsync(running);
    }

    [TestMethod]
    public async Task More_than_three_restarts_within_five_seconds_end_the_daemon()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);

        for (int restarts = 1; restarts <= 3; restarts++)
        {
            third.Crash();
            await WaitForStartsAsync("Third", restarts + 1);
        }

        third.Crash();
        Assert.IsFalse(await running.WaitAsync(Waiting.Limit));
        Assert.AreEqual(4, CountStarts("Third"));
        Assert.HasCount(4, log.Entries);

        // The other services run until the daemon stops them.
        Assert.IsFalse(second.ExecuteTask!.IsCompleted);
        await supervisor.StopAsync();
        Assert.AreSequenceEqual(["Second stops", "First stops"], journal.TakeLast(2));
    }

    [TestMethod]
    public async Task Crashes_during_a_longer_time_do_not_end_the_daemon()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);

        for (int restarts = 1; restarts <= 3; restarts++)
        {
            third.Crash();
            await WaitForStartsAsync("Third", restarts + 1);
        }

        long latestRestart = Clock.MonotonicMilliseconds;
        await Waiting.UntilAsync(() => Clock.MonotonicMilliseconds > latestRestart + 5_000);
        third.Crash();
        await WaitForStartsAsync("Third", 5);
        await StopAsync(running);
    }

    [TestMethod]
    public async Task A_failed_restart_counts_as_another_crash_and_the_next_attempt_continues_with_the_same_service()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);
        int attempts = 0;
        third.BeforeStart = _ => ++attempts <= 2 ? throw new IOException("the disk is full") : Task.CompletedTask;
        journal.Clear();
        second.Crash();
        await Waiting.UntilAsync(() => journal.Count == 3);
        Assert.AreSequenceEqual(["Third stops", "Second starts", "Third starts"], journal);

        Assert.AreSequenceEqual(
            [
                "[error] The service Second ended because of an internal error.",
                "[error] The recorder could not start the service Third again.",
                "[error] The recorder could not start the service Third again.",
            ],
            log.Entries);

        // The two failed attempts and the successful one are three restarts.
        second.Crash();
        Assert.IsFalse(await running.WaitAsync(Waiting.Limit));
        Assert.AreEqual(2, CountStarts("Second") + CountStarts("Third"));
        await supervisor.StopAsync();
    }

    // The third service depends on the first one, so its start fails until the first one runs again.
    [TestMethod]
    public async Task A_crash_of_an_earlier_service_during_a_restart_restarts_it_as_well()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);
        bool hasCrashed = false;

        third.BeforeStart = _ =>
        {
            if (!hasCrashed)
            {
                hasCrashed = true;
                first.Crash();
            }

            return first.IsCrashed ? throw new ServiceNotRunningException("First") : Task.CompletedTask;
        };

        journal.Clear();
        third.Crash();
        await Waiting.UntilAsync(() => journal.Count == 4);
        Assert.AreSequenceEqual(["Second stops", "First starts", "Second starts", "Third starts"], journal);

        Assert.AreSequenceEqual(
            [
                "[error] The service Third ended because of an internal error.",
                "[error] The recorder could not start the service Third again.",
                "[error] The service First ended because of an internal error.",
            ],
            log.Entries);

        await StopAsync(running);
    }

    [TestMethod]
    public async Task A_service_that_cannot_be_started_again_ends_the_daemon()
    {
        await supervisor.StartAsync(CancellationToken.None);
        third.BeforeStart = _ => throw new IOException("the disk is full");
        third.Crash();
        Assert.IsFalse(await supervisor.RunAsync(stopRequest.Token).WaitAsync(Waiting.Limit));

        Assert.HasCount(
            3, log.Entries.Where(entry => entry == "[error] The recorder could not start the service Third again."));
        await supervisor.StopAsync();
        Assert.IsTrue(first.ExecuteTask!.IsCompleted);
    }

    [TestMethod]
    public async Task A_failed_first_start_stops_the_started_services_and_reports_the_original_error()
    {
        var problem = new IOException("the disk is full");
        third.BeforeStart = _ => throw problem;

        InvalidOperationException error = await Assert.ThrowsExactlyAsync<InvalidOperationException>(
            () => supervisor.StartAsync(CancellationToken.None));

        Assert.AreEqual("the service Third could not start", error.Message);
        Assert.AreSame(problem, error.InnerException);
        Assert.AreSequenceEqual(["First starts", "Second starts", "Second stops", "First stops"], journal);
    }

    [TestMethod]
    public async Task A_refused_start_already_explains_the_reason_to_the_user()
    {
        var refusal = new StartRefusedException("the configuration is invalid");
        second.BeforeStart = _ => throw refusal;

        Assert.AreSame(
            refusal,
            await Assert.ThrowsExactlyAsync<StartRefusedException>(
                () => supervisor.StartAsync(CancellationToken.None)));

        Assert.AreSequenceEqual(["First starts", "First stops"], journal);
    }

    [TestMethod]
    public async Task A_stop_request_during_the_first_start_stops_the_started_services()
    {
        second.BeforeStart = WaitForCancellationAsync;
        Task starting = supervisor.StartAsync(stopRequest.Token);
        await Waiting.UntilAsync(() => second.IsStarting);
        await stopRequest.CancelAsync();
        await Assert.ThrowsAsync<OperationCanceledException>(() => starting);
        Assert.AreSequenceEqual(["First starts", "First stops"], journal);
    }

    [TestMethod]
    public async Task A_service_that_does_not_stop_in_time_is_abandoned()
    {
        second.IgnoresStop = true;
        await supervisor.StartAsync(CancellationToken.None);
        journal.Clear();
        await supervisor.StopAsync().WaitAsync(Waiting.Limit);
        Assert.AreSequenceEqual(["Third stops", "First stops"], journal);
        Assert.IsFalse(second.ExecuteTask!.IsCompleted);
        Assert.AreSequenceEqual(["[error] The service Second did not stop within 0.05 s."], log.Entries);
    }

    // The abandoned run and a new run of the same service would use the same state.
    [TestMethod]
    public async Task A_service_that_does_not_stop_during_a_restart_ends_the_daemon()
    {
        third.IgnoresStop = true;
        await supervisor.StartAsync(CancellationToken.None);
        journal.Clear();
        second.Crash();
        Assert.IsFalse(await supervisor.RunAsync(stopRequest.Token).WaitAsync(Waiting.Limit));
        Assert.IsEmpty(journal);
        await supervisor.StopAsync();
        Assert.AreSequenceEqual(["First stops"], journal);
    }

    [TestMethod]
    public async Task A_stop_request_during_a_restart_ends_the_restart()
    {
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);
        second.BeforeStart = WaitForCancellationAsync;
        journal.Clear();
        second.Crash();
        await Waiting.UntilAsync(() => second.IsStarting);
        await stopRequest.CancelAsync();
        Assert.IsTrue(await running.WaitAsync(Waiting.Limit));
        await supervisor.StopAsync();
        Assert.AreSequenceEqual(["Third stops", "First stops"], journal);

        // The cancelled start is not an error.
        Assert.AreSequenceEqual(["[error] The service Second ended because of an internal error."], log.Entries);
    }

    private static Task WaitForCancellationAsync(CancellationToken cancellationToken)
    {
        return Task.Delay(Timeout.InfiniteTimeSpan, cancellationToken);
    }

    private int CountStarts(string service)
    {
        return journal.Count(entry => entry == $"{service} starts");
    }

    private async Task WaitForStartsAsync(string service, int count)
    {
        await Waiting.UntilAsync(() => CountStarts(service) == count);
    }

    private async Task StopAsync(Task<bool> running)
    {
        await stopRequest.CancelAsync();
        Assert.IsTrue(await running.WaitAsync(Waiting.Limit));
        await supervisor.StopAsync();
    }

    /// <summary>
    /// A service that crashes when the test requires it. It writes its starts and stops to a journal.
    /// </summary>
    private abstract class InventedService(ConcurrentQueue<string> journal) : Service
    {
        private TaskCompletionSource crash = new();
        private TaskCompletionSource executing = new();

        /// <summary>Runs at the beginning of each start.</summary>
        public Func<CancellationToken, Task> BeforeStart { get; set; } = _ => Task.CompletedTask;

        /// <summary>True from a crash until the next start.</summary>
        public bool IsCrashed => crash.Task.IsFaulted;

        /// <summary>True from the beginning of a start until the service runs.</summary>
        public bool IsStarting { get; private set; }

        /// <summary>If this is true, the service continues to run after a stop.</summary>
        public bool IgnoresStop { get; set; }

        public override TimeSpan StopLimit => IgnoresStop ? TimeSpan.FromMilliseconds(50) : Waiting.Limit;

        public void Crash()
        {
            crash.SetException(new InvalidOperationException("a crash"));
        }

        public override async Task StartAsync(CancellationToken cancellationToken)
        {
            IsStarting = true;
            await BeforeStart(cancellationToken);
            crash = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            executing = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
            await base.StartAsync(cancellationToken);

            // .NET calls ExecuteAsync on another thread, and not at all if the service is stopped before this.
            await executing.Task;
            IsStarting = false;
            journal.Enqueue($"{GetType().Name} starts");
        }

        public override async Task StopAsync(CancellationToken cancellationToken)
        {
            bool wasRunning = ExecuteTask is { IsCompleted: false };
            await base.StopAsync(cancellationToken);

            if (wasRunning && ExecuteTask!.IsCompleted)
            {
                journal.Enqueue($"{GetType().Name} stops");
            }
        }

        protected override Task ExecuteAsync(CancellationToken stoppingToken)
        {
            executing.SetResult();
            return IgnoresStop ? crash.Task : crash.Task.WaitAsync(stoppingToken);
        }
    }

    private sealed class First(ConcurrentQueue<string> journal) : InventedService(journal);

    private sealed class Second(ConcurrentQueue<string> journal) : InventedService(journal);

    private sealed class Third(ConcurrentQueue<string> journal) : InventedService(journal);
}
