using Deribad.Alerts;
using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// The requests to the worker while it is measuring (wiki/developers/protocol.md). They throw a
/// <see cref="WorkerException"/> if the worker does not return a result.
/// </summary>
internal sealed class WorkerRequests(Worker worker)
{
    // The maximum number of minutes in an alerts.evaluate request. A minute requires about 134 bytes, so the request
    // remains below 3 MiB. The worker permits 64 MiB.
    private const int MinutesPerRequest = 20_000;

    // The worker responds to sampling.next after 30 seconds even if there are no records.
    private static readonly TimeSpan NextRecordsTimeout = TimeSpan.FromSeconds(35);

    // The evaluation normally takes a few milliseconds. The alerts cannot respond to other services in the meantime.
    private static readonly TimeSpan EvaluationTimeout = TimeSpan.FromSeconds(5);

    // The diagnosis normally takes less than 100 milliseconds. After this timeout, the notification is sent without the
    // cause of the problem, because a delay would be worse.
    private static readonly TimeSpan PlaceTimeout = TimeSpan.FromSeconds(2);

    /// <summary>
    /// Returns the records after the number <paramref name="afterNumber"/>, or all records since the start of the
    /// measurement if it is null. The worker waits up to 30 seconds for a record.
    /// </summary>
    public Task<NextRecords> NextRecordsAsync(long? afterNumber, TimeSpan? timeout = null)
    {
        return RequestRecordsAsync(new NextRecordsArguments { After = afterNumber }, timeout ?? NextRecordsTimeout);
    }

    /// <summary>
    /// Returns the first records of the hourly file that was the newest one at the given time, or of the oldest file if
    /// the log begins later. The first records can therefore be older than the given time.
    /// </summary>
    public Task<NextRecords> RecordsSinceAsync(long unixSeconds, TimeSpan timeout)
    {
        return RequestRecordsAsync(new NextRecordsArguments { After = null, SinceUnixSeconds = unixSeconds }, timeout);
    }

    /// <summary>
    /// Evaluates alerts with <c>alerts.evaluate</c> and returns the results in the order of
    /// <paramref name="evaluations"/>. Large numbers of minutes are split into several consecutive requests.
    /// </summary>
    public async Task<IReadOnlyList<PatternOutcome>> EvaluateAlertsAsync(
        IReadOnlyList<RequestedEvaluation> evaluations)
    {
        List<PatternOutcome> outcomes = [];

        foreach (List<RequestedEvaluation> evaluationsOfRequest in SplitIntoRequests(evaluations))
        {
            AlertEvaluations result = await worker.RequestAsync(
                "alerts.evaluate",
                new EvaluateArguments { Evaluations = evaluationsOfRequest },
                Json.Types.EvaluateArguments,
                Json.Types.AlertEvaluations,
                EvaluationTimeout);

            outcomes.AddRange(result.Evaluations.Select(AlertRules.OutcomeOf));
        }

        return outcomes;
    }

    /// <summary>
    /// Returns a sentence about the cause of the current problem, such as "The problem is in your Wi-Fi connection.",
    /// or null if there is no problem or its cause is unknown.
    /// </summary>
    public async Task<string?> PlaceOfProblemAsync()
    {
        ProblemPlace result = await worker.RequestAsync(
            "problem.place", new NoArguments(), Json.Types.NoArguments, Json.Types.ProblemPlace, PlaceTimeout);

        return result.Place;
    }

    private Task<NextRecords> RequestRecordsAsync(NextRecordsArguments arguments, TimeSpan timeout)
    {
        return worker.RequestAsync(
            "sampling.next", arguments, Json.Types.NextRecordsArguments, Json.Types.NextRecords, timeout);
    }

    // A request exceeds MinutesPerRequest only if a single evaluation has more minutes.
    private static IEnumerable<List<RequestedEvaluation>> SplitIntoRequests(
        IReadOnlyList<RequestedEvaluation> evaluations)
    {
        List<RequestedEvaluation> chosen = [];
        int minuteCount = 0;

        foreach (RequestedEvaluation evaluation in evaluations)
        {
            if (chosen.Count > 0 && minuteCount + evaluation.Minutes.Count > MinutesPerRequest)
            {
                yield return chosen;
                chosen = [];
                minuteCount = 0;
            }

            chosen.Add(evaluation);
            minuteCount += evaluation.Minutes.Count;
        }

        yield return chosen;
    }
}
