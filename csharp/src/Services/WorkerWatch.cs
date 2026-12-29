using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Detects a worker that no longer functions. <see cref="FindFailure"/> reports two problems:
/// <list type="bullet">
/// <item>The worker did not respond to two consecutive requests.</item>
/// <item>The worker did not deliver a minute for 3 minutes while the computer was awake. This is not a problem if the
/// configuration has no targets.</item>
/// </list>
/// All times are readings of <see cref="Clock.MonotonicMilliseconds"/>, which pauses while the computer sleeps. This
/// clock continues if only the daemon is suspended, for example by the signal SIGSTOP. In that case, the times are
/// reset, because the worker did not cause the delay.
/// </summary>
internal sealed class WorkerWatch(long nowMilliseconds)
{
    private const int ToleratedUnansweredRequests = 1;

    // The record of a minute arrives at most 75 seconds after the end of the minute. Therefore, up to 135 seconds can
    // pass between two records.
    private const long LongestTimeWithoutMinuteMilliseconds = 3 * 60 * 1000;

    // The timeout of a request is 35 seconds. If a request took longer than this, the daemon itself was suspended.
    private const long LongestRequestMilliseconds = 45 * 1000;

    // The time of the latest minute or of the last reset.
    private long waitsSinceMilliseconds = nowMilliseconds;
    private int unansweredRequests;

    // The latest response if it was an error.
    private string? errorMessage;

    // False if the latest record of the targets is empty.
    private bool hasTargets = true;

    /// <summary>Resets the state for a new worker.</summary>
    public void StartAgain(long nowMilliseconds)
    {
        waitsSinceMilliseconds = nowMilliseconds;
        unansweredRequests = 0;
        errorMessage = null;
    }

    /// <summary>Adds the records of a successful <c>sampling.next</c> request.</summary>
    public void AddRecords(NextRecords nextRecords, long requestedAtMilliseconds, long answeredAtMilliseconds)
    {
        ResetAfterSuspension(requestedAtMilliseconds, answeredAtMilliseconds);
        unansweredRequests = 0;
        errorMessage = null;

        foreach (WorkerRecord record in nextRecords.UsedRecords)
        {
            if (record is TargetsRecord targets)
            {
                hasTargets = targets.Targets.Count > 0;
            }

            // The worker measures, or it has started to measure a new set of targets.
            if (record is MinuteRecord or TargetsRecord)
            {
                waitsSinceMilliseconds = answeredAtMilliseconds;
            }
        }
    }

    /// <summary>Adds the error of a <c>sampling.next</c> request.</summary>
    public void AddError(WorkerException error, long requestedAtMilliseconds, long answeredAtMilliseconds)
    {
        ResetAfterSuspension(requestedAtMilliseconds, answeredAtMilliseconds);

        switch (error.Kind)
        {
            case WorkerException.DidNotAnswer:
                unansweredRequests++;
                break;

            // The daemon is already starting another worker.
            case WorkerException.Unavailable:
                StartAgain(answeredAtMilliseconds);
                break;

            default:
                unansweredRequests = 0;
                errorMessage = error.Message;
                break;
        }
    }

    /// <summary>Returns the reason why the daemon must replace the worker, or null.</summary>
    public WorkerFailure? FindFailure(long nowMilliseconds)
    {
        if (unansweredRequests > ToleratedUnansweredRequests)
        {
            return new WorkerFailure(
                WorkerFailureReason.DidNotAnswer, "the process that sends the pings is no longer responding");
        }

        if (!hasTargets || nowMilliseconds - waitsSinceMilliseconds <= LongestTimeWithoutMinuteMilliseconds)
        {
            return null;
        }

        return errorMessage is null
            ? new WorkerFailure(
                WorkerFailureReason.DidNotMeasure,
                "the process that sends the pings has not delivered results for 3 minutes")
            : new WorkerFailure(
                WorkerFailureReason.AnsweredWithErrors,
                "the process that sends the pings has not delivered results for 3 minutes and responded to the " +
                $"latest request with an error: {errorMessage}");
    }

    private void ResetAfterSuspension(long requestedAtMilliseconds, long answeredAtMilliseconds)
    {
        if (answeredAtMilliseconds - requestedAtMilliseconds > LongestRequestMilliseconds)
        {
            StartAgain(answeredAtMilliseconds);
        }
    }
}
