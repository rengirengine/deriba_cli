using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class MailboxServiceTests : IDisposable
{
    // Only the handlers of the service change this list, so it needs no lock.
    private readonly List<string> journal = [];
    private readonly InventedService service;

    public MailboxServiceTests()
    {
        service = new InventedService(journal);
    }

    public void Dispose()
    {
        service.Dispose();
    }

    [TestMethod]
    public async Task Calls_are_handled_one_after_another_in_the_order_of_arrival()
    {
        await service.StartAsync(CancellationToken.None);

        Task<int>[] calls =
        [
            .. Enumerable.Range(1, 20).Select(number => service.CallAsync(async () =>
            {
                journal.Add($"{number} begins");
                await Task.Yield();
                journal.Add($"{number} ends");
                return number;
            })),
        ];

        Assert.AreSequenceEqual(Enumerable.Range(1, 20), await Task.WhenAll(calls));

        Assert.AreSequenceEqual(
            Enumerable.Range(1, 20).SelectMany(number => new[] { $"{number} begins", $"{number} ends" }), journal);

        await service.StopAsync();
    }

    [TestMethod]
    public async Task A_call_to_a_service_that_is_not_running_fails_at_once()
    {
        await AssertNotRunningAsync();
        await service.StartAsync(CancellationToken.None);
        Assert.IsTrue(service.IsRunning);
        await service.StopAsync();
        await AssertNotRunningAsync();

        await service.StartAsync(CancellationToken.None);
        await Assert.ThrowsExactlyAsync<ServiceEndedException>(() => service.CallAsync(Crash));
        await AssertNotRunningAsync();
    }

    [TestMethod]
    public async Task A_crash_in_a_handler_fails_its_call_the_waiting_calls_and_the_service()
    {
        var release = new TaskCompletionSource<int>();
        await service.StartAsync(CancellationToken.None);
        Task<int> crashing = service.CallAsync(() => release.Task);
        Task<string> waiting = service.CallAsync(() => AddAsync("must not be handled"));
        var problem = new InvalidOperationException("a bug");
        release.SetException(problem);

        foreach (Task call in new Task[] { crashing, waiting })
        {
            ServiceEndedException error = await Assert.ThrowsExactlyAsync<ServiceEndedException>(() => call);
            Assert.AreEqual("InventedService ended before it responded", error.Message);
            Assert.AreSame(problem, error.InnerException);
        }

        Assert.AreSame(
            problem, await Assert.ThrowsExactlyAsync<InvalidOperationException>(() => service.ExecuteTask!));

        Assert.AreSequenceEqual(["terminated"], journal);
    }

    [TestMethod]
    public async Task A_service_handles_other_calls_until_it_answers_a_deferred_one()
    {
        TaskCompletionSource<string>? deferred = null;
        await service.StartAsync(CancellationToken.None);

        Task<string> waiting = service.CallAsync<string>(answer =>
        {
            deferred = answer;
            return Task.CompletedTask;
        });

        Assert.AreEqual("another call", await service.CallAsync(() => AddAsync("another call")));
        Assert.IsFalse(waiting.IsCompleted);
        service.Send(() => Task.FromResult(deferred!.TrySetResult("the answer")));
        Assert.AreEqual("the answer", await waiting.WaitAsync(Waiting.Limit));
        await service.StopAsync();
    }

    [TestMethod]
    public async Task A_deferred_call_without_an_answer_ends_when_the_service_stops()
    {
        await service.StartAsync(CancellationToken.None);
        Task<string> waiting = service.CallAsync<string>(_ => Task.CompletedTask);
        await service.StopAsync();
        ServiceEndedException error = await Assert.ThrowsExactlyAsync<ServiceEndedException>(() => waiting);
        Assert.IsNull(error.InnerException);
    }

    [TestMethod]
    public async Task Messages_that_were_queued_before_a_stop_are_still_handled_before_the_service_terminates()
    {
        var release = new TaskCompletionSource<string>();
        await service.StartAsync(CancellationToken.None);
        Task<string> blocking = service.CallAsync(() => release.Task);
        service.Send(() => AddAsync("the message"));
        Task<string> call = service.CallAsync(() => AddAsync("the call"));
        Task stopping = service.StopAsync();
        await AssertNotRunningOrStoppingAsync();
        release.SetResult("released");
        await stopping;
        Assert.AreEqual("released", await blocking);
        Assert.AreEqual("the call", await call);
        Assert.AreSequenceEqual(["the message", "the call", "terminated"], journal);
        Assert.IsTrue(service.ExecuteTask!.IsCompletedSuccessfully);
    }

    [TestMethod]
    public async Task A_message_to_a_service_that_is_not_running_is_discarded()
    {
        service.Send(() => AddAsync("before the start"));
        await service.StartAsync(CancellationToken.None);
        await service.StopAsync();
        service.Send(() => AddAsync("after the stop"));
        await service.StartAsync(CancellationToken.None);
        await service.StopAsync();
        Assert.AreSequenceEqual(["terminated", "terminated"], journal);
    }

    [TestMethod]
    public async Task Messages_that_arrive_during_the_initialization_are_handled_afterwards()
    {
        var initialization = new TaskCompletionSource();

        service.Initialize = async _ =>
        {
            await initialization.Task;
            journal.Add("initialized");
        };

        Task starting = service.StartAsync(CancellationToken.None);
        Task<string> call = service.CallAsync(() => AddAsync("handled"));
        initialization.SetResult();
        await starting;
        Assert.AreEqual("handled", await call.WaitAsync(Waiting.Limit));
        Assert.AreSequenceEqual(["initialized", "handled"], journal);
        await service.StopAsync();
    }

    [TestMethod]
    public async Task A_failed_initialization_fails_the_start_and_the_waiting_calls()
    {
        var initialization = new TaskCompletionSource();
        var problem = new IOException("the disk is full");
        service.Initialize = _ => initialization.Task;
        Task starting = service.StartAsync(CancellationToken.None);
        Task<string> waiting = service.CallAsync(() => AddAsync("must not be handled"));
        initialization.SetException(problem);
        Assert.AreSame(problem, await Assert.ThrowsExactlyAsync<IOException>(() => starting));

        ServiceEndedException error = await Assert.ThrowsExactlyAsync<ServiceEndedException>(
            () => waiting.WaitAsync(Waiting.Limit));

        Assert.AreSame(problem, error.InnerException);
        await AssertNotRunningAsync();
        Assert.IsEmpty(journal);
    }

    // The supervisor cancels a start when the daemon stops.
    [TestMethod]
    public async Task A_cancelled_start_fails_the_waiting_calls()
    {
        using var cancellation = new CancellationTokenSource();
        var initialization = new TaskCompletionSource();
        service.Initialize = _ => initialization.Task;
        Task starting = service.StartAsync(cancellation.Token);
        Task<string> waiting = service.CallAsync(() => AddAsync("must not be handled"));
        await cancellation.CancelAsync();
        initialization.SetResult();
        await Assert.ThrowsAsync<OperationCanceledException>(() => starting);
        await Assert.ThrowsExactlyAsync<ServiceEndedException>(() => waiting.WaitAsync(Waiting.Limit));
        await AssertNotRunningAsync();
    }

    private static Task<string> Crash()
    {
        throw new InvalidOperationException("a crash");
    }

    private Task<string> AddAsync(string entry)
    {
        journal.Add(entry);
        return Task.FromResult(entry);
    }

    private async Task AssertNotRunningAsync()
    {
        Assert.IsFalse(service.IsRunning);
        await AssertNotRunningOrStoppingAsync();
    }

    // A service that is stopping handles its queued messages, but it does not accept others.
    private async Task AssertNotRunningOrStoppingAsync()
    {
        ServiceNotRunningException error = await Assert.ThrowsExactlyAsync<ServiceNotRunningException>(
            () => service.CallAsync(() => AddAsync("must not be handled")));

        Assert.AreEqual("InventedService is not running", error.Message);
    }

    /// <summary>A service whose handlers are functions of the test.</summary>
    private sealed class InventedService(List<string> journal) : MailboxService
    {
        public Func<CancellationToken, Task> Initialize { get; set; } = _ => Task.CompletedTask;

        public new void Send(Func<Task> handleMessage)
        {
            base.Send(handleMessage);
        }

        public new Task<T> CallAsync<T>(Func<Task<T>> handleCall)
        {
            return base.CallAsync(handleCall);
        }

        public new Task<T> CallAsync<T>(Func<TaskCompletionSource<T>, Task> handleCall)
        {
            return base.CallAsync(handleCall);
        }

        protected override Task InitializeAsync(CancellationToken cancellationToken)
        {
            return Initialize(cancellationToken);
        }

        protected override Task TerminateAsync()
        {
            journal.Add("terminated");
            return Task.CompletedTask;
        }
    }
}
