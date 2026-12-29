using System.Threading.Channels;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Services;

/// <summary>The test receives the requests to the worker and responds to them.</summary>
[TestClass]
public sealed class RecordReaderTests : IAsyncDisposable
{
    private const string NotReceived = "[error] The recorder did not receive the latest results of the pings: ";

    private static readonly WorkerException Unanswered =
        new(WorkerException.DidNotAnswer, "the worker did not respond to sampling.next within 35 s");

    private static readonly WorkerFailure NotResponding =
        new(WorkerFailureReason.DidNotAnswer, "the process that sends the pings is no longer responding");

    private readonly Channel<Request> requests = Channel.CreateUnbounded<Request>();
    private readonly Channel<NextRecords> handledRecords = Channel.CreateUnbounded<NextRecords>();
    private readonly Channel<WorkerFailure> replacements = Channel.CreateUnbounded<WorkerFailure>();
    private readonly TestLog log = new();
    private readonly RecordReader reader;

    // The function to which the service passes the records. Some tests replace it.
    private Func<NextRecords, Task<bool>> handleRecords = _ => Task.FromResult(true);

    // The time of the clock that the service reads.
    private long nowMilliseconds;

    public RecordReaderTests()
    {
        reader = new RecordReader(RequestAsync, HandleAsync, failure => replacements.Writer.TryWrite(failure), log)
        {
            MonotonicMilliseconds = () => Volatile.Read(ref nowMilliseconds),
            PauseAfterError = TimeSpan.FromMilliseconds(1),
        };
    }

    public async ValueTask DisposeAsync()
    {
        await reader.StopAsync();
        reader.Dispose();
    }

    [TestMethod]
    public async Task Each_request_continues_after_the_last_record_of_the_recorder()
    {
        await reader.StartAsync(CancellationToken.None);
        NextRecords first = NextRecords(TargetsRecord(1, Target("A")), UnusedRecord(1_797_923_400_020));
        await AnswerAsync(null, first);
        Assert.AreSame(first, await NextHandledAsync());

        // The worker responds without records after 30 seconds.
        await AnswerAsync(1_797_923_400_020, NextRecords());
        Assert.IsEmpty((await NextHandledAsync()).Records);

        // Records that the daemon does not use also have a number.
        await AnswerAsync(1_797_923_400_020, NextRecords(UnusedRecord(1_797_923_400_021)));
        await NextRequestAsync(1_797_923_400_021);
    }

    [TestMethod]
    public async Task The_service_starts_again_after_an_internal_error()
    {
        using var stopRequest = new CancellationTokenSource();
        var supervisor = new Supervisor([reader], log);
        await supervisor.StartAsync(CancellationToken.None);
        Task<bool> running = supervisor.RunAsync(stopRequest.Token);

        await AnswerAsync(null, NextRecords(UnusedRecord(1)));
        (await NextRequestAsync(1)).SetException(new InvalidOperationException("an internal error"));
        await NextRequestAsync(null);

        await stopRequest.CancelAsync();
        Assert.IsTrue(await running);
    }

    [TestMethod]
    public async Task A_problem_of_the_disk_reaches_the_recorder_with_the_records()
    {
        await reader.StartAsync(CancellationToken.None);
        NextRecords records = NextRecords() with { Problem = "writing the ping log: no space left on device" };
        await AnswerAsync(null, records);
        Assert.AreSame(records, await NextHandledAsync());
    }

    [TestMethod]
    public async Task A_worker_that_does_not_know_the_last_record_is_asked_for_the_records_since_its_start()
    {
        await reader.StartAsync(CancellationToken.None);
        await AnswerAsync(null, NextRecords(UnusedRecord(7)));
        await NextHandledAsync();

        NextRecords incomplete = NextRecords(Minute(0, TargetMinute("A", 0)), UnusedRecord(9)) with
        {
            RecordsAreMissing = true,
        };

        await AnswerAsync(7, incomplete);

        // No other records exist, so the daemon uses these although earlier ones are missing.
        await AnswerAsync(null, incomplete);
        Assert.AreSame(incomplete, await NextHandledAsync());
        await NextRequestAsync(9);
        Assert.IsFalse(handledRecords.Reader.TryRead(out _));
    }

    [TestMethod]
    public async Task A_worker_that_answers_late_is_not_replaced()
    {
        await reader.StartAsync(CancellationToken.None);
        await RefuseAsync(null, Unanswered);
        await AnswerAsync(null, NextRecords(UnusedRecord(1)));
        await RefuseAsync(1, Unanswered);
        await AnswerAsync(1, NextRecords(UnusedRecord(2)));
        await NextRequestAsync(2);
        AssertNotReplaced();

        string entry = $"{NotReceived}{Unanswered.Message}.";
        Assert.AreSequenceEqual([entry, entry], log.Entries);
    }

    [TestMethod]
    public async Task A_worker_that_never_answers_is_replaced_after_each_second_request()
    {
        await reader.StartAsync(CancellationToken.None);
        await RefuseAsync(null, Unanswered);
        await RefuseAsync(null, Unanswered);
        Assert.AreEqual(NotResponding, await NextReplacementAsync());

        await RefuseAsync(null, Unanswered);
        TaskCompletionSource<NextRecords> answer = await NextRequestAsync(null);
        AssertNotReplaced();
        answer.SetException(Unanswered);
        Assert.AreEqual(NotResponding, await NextReplacementAsync());

        // A repeated error is logged only once.
        Assert.AreSequenceEqual([$"{NotReceived}{Unanswered.Message}."], log.Entries);
    }

    [TestMethod]
    public async Task After_an_error_the_service_asks_for_the_same_records_again()
    {
        await reader.StartAsync(CancellationToken.None);
        await AnswerAsync(null, NextRecords(UnusedRecord(7)));
        var error = new WorkerException("data_directory_failed", "reading the ping log: permission denied");
        await RefuseAsync(7, error);
        await RefuseAsync(7, error);
        await NextRequestAsync(7);
        Assert.AreSequenceEqual([$"{NotReceived}reading the ping log: permission denied."], log.Entries);
    }

    [TestMethod]
    public async Task A_worker_that_stops_or_restarts_is_not_an_error()
    {
        await reader.StartAsync(CancellationToken.None);

        await RefuseAsync(
            null, new WorkerException(WorkerException.Stopping, "the worker received a signal to stop"));

        await RefuseAsync(null, new WorkerException(WorkerException.Unavailable, "the worker is restarting"));
        await NextRequestAsync(null);
        Assert.IsEmpty(log.Entries);
        Assert.IsFalse(handledRecords.Reader.TryRead(out _));
    }

    // The coordinator refuses records during its start and during a reload.
    [TestMethod]
    public async Task The_service_asks_for_the_same_records_again_when_the_coordinator_did_not_take_them()
    {
        int attempts = 0;

        handleRecords = _ => ++attempts switch
        {
            1 => throw new ServiceNotRunningException("Coordinator"),
            2 => Task.FromResult(false),
            _ => Task.FromResult(true),
        };

        await reader.StartAsync(CancellationToken.None);
        NextRecords records = NextRecords(UnusedRecord(7));

        for (int attempt = 1; attempt <= 3; attempt++)
        {
            await AnswerAsync(null, records);
            Assert.AreSame(records, await NextHandledAsync());
        }

        await NextRequestAsync(7);
    }

    [TestMethod]
    public async Task Records_that_cause_an_internal_error_are_not_handed_over_again()
    {
        handleRecords = _ => throw new ServiceEndedException("Coordinator", new InvalidOperationException("a bug"));
        await reader.StartAsync(CancellationToken.None);
        await AnswerAsync(null, NextRecords(UnusedRecord(7)));
        await NextHandledAsync();
        await NextRequestAsync(7);
    }

    // The clock pauses while the computer sleeps, so it measures only the time in which the worker could measure.
    [TestMethod]
    public async Task A_worker_that_does_not_finish_a_minute_for_3_minutes_awake_is_replaced()
    {
        await reader.StartAsync(CancellationToken.None);
        await AnswerAsync(null, NextRecords(TargetsRecord(0.001, Target("A"))));

        // The worker responds to each request after 30 seconds.
        for (int seconds = 30; seconds <= 180; seconds += 30)
        {
            await AnswerAsync(1, NextRecords(), at: seconds * 1000);
        }

        TaskCompletionSource<NextRecords> answer = await NextRequestAsync(1);
        AssertNotReplaced();
        Volatile.Write(ref nowMilliseconds, 180_001);
        answer.SetResult(NextRecords());

        Assert.AreEqual(
            new WorkerFailure(
                WorkerFailureReason.DidNotMeasure,
                "the process that sends the pings has not delivered results for 3 minutes"),
            await NextReplacementAsync());

        // The next worker has another 3 minutes.
        await AnswerAsync(1, NextRecords());
        await NextRequestAsync(1);
        AssertNotReplaced();
    }

    [TestMethod]
    public async Task A_worker_is_not_replaced_because_the_recorder_stood_still_during_a_request()
    {
        await reader.StartAsync(CancellationToken.None);
        await AnswerAsync(null, NextRecords(TargetsRecord(0.001, Target("A"))));
        await AnswerAsync(1, NextRecords(), at: 190_000);
        await NextRequestAsync(1);
        AssertNotReplaced();
    }

    [TestMethod]
    public async Task A_worker_is_not_replaced_because_the_coordinator_took_long_for_the_records()
    {
        var taken = new TaskCompletionSource<bool>();
        handleRecords = _ => taken.Task;
        await reader.StartAsync(CancellationToken.None);
        await AnswerAsync(null, NextRecords(Minute(0, TargetMinute("A", 0)), UnusedRecord(1)));
        await NextHandledAsync();
        Volatile.Write(ref nowMilliseconds, 180_001);
        taken.SetResult(true);
        await NextRequestAsync(1);
        AssertNotReplaced();
    }

    // Returns a record of a kind that the daemon does not use.
    private static WorkerRecord UnusedRecord(long recordNumber)
    {
        return new WorkerRecord { RecordNumber = recordNumber };
    }

    private Task<NextRecords> RequestAsync(long? afterNumber)
    {
        var answer = new TaskCompletionSource<NextRecords>(TaskCreationOptions.RunContinuationsAsynchronously);
        requests.Writer.TryWrite(new Request(afterNumber, answer));
        return answer.Task;
    }

    private Task<bool> HandleAsync(NextRecords records)
    {
        handledRecords.Writer.TryWrite(records);
        return handleRecords(records);
    }

    // Waits for the next request, which must continue after this number. Returns the object that receives the answer.
    private async Task<TaskCompletionSource<NextRecords>> NextRequestAsync(long? afterNumber)
    {
        Request request = await NextAsync(requests);
        Assert.AreEqual(afterNumber, request.AfterNumber);
        return request.Answer;
    }

    // Responds to the next request, which must continue after this number. With `at`, the clock then has this time.
    private async Task AnswerAsync(long? afterNumber, NextRecords records, long? at = null)
    {
        TaskCompletionSource<NextRecords> answer = await NextRequestAsync(afterNumber);
        Volatile.Write(ref nowMilliseconds, at ?? nowMilliseconds);
        answer.SetResult(records);
    }

    private async Task RefuseAsync(long? afterNumber, WorkerException error)
    {
        (await NextRequestAsync(afterNumber)).SetException(error);
    }

    private Task<NextRecords> NextHandledAsync()
    {
        return NextAsync(handledRecords);
    }

    private Task<WorkerFailure> NextReplacementAsync()
    {
        return NextAsync(replacements);
    }

    private void AssertNotReplaced()
    {
        Assert.IsFalse(replacements.Reader.TryRead(out _));
    }

    private static Task<T> NextAsync<T>(Channel<T> channel)
    {
        return channel.Reader.ReadAsync().AsTask().WaitAsync(Waiting.Limit);
    }

    /// <summary>A request for the records after a number.</summary>
    private sealed record Request(long? AfterNumber, TaskCompletionSource<NextRecords> Answer);
}
