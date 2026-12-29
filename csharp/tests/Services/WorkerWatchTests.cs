using Deribad.Protocol;
using Deribad.Services;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class WorkerWatchTests
{
    private const long ThreeMinutes = 180_000;

    private static readonly WorkerException Unanswered =
        new(WorkerException.DidNotAnswer, "the worker did not respond to sampling.next within 35 s");

    // The daemon started at time 0.
    private readonly WorkerWatch watch = new(nowMilliseconds: 0);

    [TestMethod]
    public void A_worker_is_replaced_after_two_requests_in_a_row_without_an_answer()
    {
        AddError(Unanswered, at: 1);
        Assert.IsNull(watch.FindFailure(2));
        AddError(Unanswered, at: 2);

        Assert.AreEqual(
            new WorkerFailure(
                WorkerFailureReason.DidNotAnswer, "the process that sends the pings is no longer responding"),
            watch.FindFailure(3));
    }

    [TestMethod]
    [DataRow(true)]
    [DataRow(false)]
    public void An_answer_between_two_unanswered_requests_proves_that_the_worker_responds(bool isSuccessful)
    {
        AddError(Unanswered, at: 1);

        if (isSuccessful)
        {
            AddRecords(at: 2);
        }
        else
        {
            AddError(new WorkerException("internal_error", "a bug"), at: 2);
        }

        AddError(Unanswered, at: 3);
        Assert.IsNull(watch.FindFailure(4));
    }

    [TestMethod]
    public void A_worker_is_replaced_after_3_minutes_awake_without_a_new_minute()
    {
        AddRecords(at: 10, TargetsRecord(1, Target("A")));
        AddRecords(at: 100_000, Minute(0, TargetMinute("A", 0)));
        AddRecords(at: 250_000);
        Assert.IsNull(watch.FindFailure(100_000 + ThreeMinutes));

        Assert.AreEqual(
            new WorkerFailure(
                WorkerFailureReason.DidNotMeasure,
                "the process that sends the pings has not delivered results for 3 minutes"),
            watch.FindFailure(100_001 + ThreeMinutes));
    }

    [TestMethod]
    public void A_worker_that_does_not_even_record_its_targets_is_replaced()
    {
        AddRecords(at: 170_000);
        AssertFailure(WorkerFailureReason.DidNotMeasure, at: ThreeMinutes + 1);
    }

    [TestMethod]
    public void Other_records_do_not_prove_that_the_worker_is_measuring()
    {
        AddRecords(at: 170_000, NetworkRecord(1, Network("IPv4 through en0")));
        AssertFailure(WorkerFailureReason.DidNotMeasure, at: ThreeMinutes + 1);
    }

    [TestMethod]
    public void A_worker_that_answers_with_errors_for_3_minutes_is_replaced_because_of_the_latest_error()
    {
        AddError(new WorkerException("internal_error", "reading the ping log: file not found"), at: 1);
        AddError(new WorkerException("internal_error", "a bug"), at: 170_000);
        Assert.IsNull(watch.FindFailure(ThreeMinutes));

        Assert.AreEqual(
            new WorkerFailure(
                WorkerFailureReason.AnsweredWithErrors,
                "the process that sends the pings has not delivered results for 3 minutes and responded to the " +
                "latest request with an error: a bug"),
            watch.FindFailure(ThreeMinutes + 1));

        // The latest response is no longer an error.
        AddRecords(at: 175_000);
        AssertFailure(WorkerFailureReason.DidNotMeasure, at: ThreeMinutes + 1);
    }

    // The timeout of a request is 35 seconds. The clock continues while only the daemon is suspended by the signal
    // SIGSTOP, so a request that takes much longer shows that the daemon was suspended.
    [TestMethod]
    public void A_recorder_that_stood_still_for_a_short_time_still_counts_the_unanswered_request()
    {
        AddRecords(at: 10, TargetsRecord(1, Target("A")));
        AddError(Unanswered, at: 35_000);
        watch.AddError(Unanswered, 35_000, 80_000);
        AssertFailure(WorkerFailureReason.DidNotAnswer, at: 80_000);
    }

    [TestMethod]
    [DataRow(true)]
    [DataRow(false)]
    public void A_recorder_that_stood_still_does_not_replace_the_worker(bool isAnswered)
    {
        AddRecords(at: 10, TargetsRecord(1, Target("A")));
        AddError(Unanswered, at: 35_000);

        if (isAnswered)
        {
            watch.AddRecords(NextRecords(), 35_000, 225_000);
        }
        else
        {
            watch.AddError(Unanswered, 35_000, 225_000);
        }

        Assert.IsNull(watch.FindFailure(225_000 + ThreeMinutes));
        AssertFailure(WorkerFailureReason.DidNotMeasure, at: 225_001 + ThreeMinutes);
    }

    [TestMethod]
    public void A_worker_without_targets_does_not_have_to_finish_a_minute()
    {
        AddRecords(at: 10, TargetsRecord(1));
        Assert.IsNull(watch.FindFailure(10 * ThreeMinutes));

        AddRecords(at: 1_000_000, TargetsRecord(2, Target("A")));
        Assert.IsNull(watch.FindFailure(1_000_000 + ThreeMinutes));
        AssertFailure(WorkerFailureReason.DidNotMeasure, at: 1_000_001 + ThreeMinutes);
    }

    [TestMethod]
    public void A_worker_that_is_restarting_gets_the_full_time()
    {
        AddError(Unanswered, at: 1);
        AddError(new WorkerException(WorkerException.Unavailable, "the worker is restarting"), at: 170_000);
        Assert.IsNull(watch.FindFailure(170_000 + ThreeMinutes));
        AddError(Unanswered, at: 170_001);
        Assert.IsNull(watch.FindFailure(170_002));
    }

    [TestMethod]
    public void A_new_worker_gets_the_full_time()
    {
        AddError(Unanswered, at: 1);
        AddError(Unanswered, at: 2);
        watch.StartAgain(3);
        Assert.IsNull(watch.FindFailure(3 + ThreeMinutes));
    }

    // Adds a response that arrived immediately after the request.
    private void AddRecords(long at, params WorkerRecord[] records)
    {
        watch.AddRecords(NextRecords(records), at, at);
    }

    private void AddError(WorkerException error, long at)
    {
        watch.AddError(error, at, at);
    }

    private void AssertFailure(WorkerFailureReason reason, long at)
    {
        Assert.AreEqual(reason, watch.FindFailure(at)?.Reason);
    }
}
