namespace Deribad.Services;

/// <summary>The values correspond to the <c>worker_exited</c> event (wiki/api.md).</summary>
internal enum WorkerFailureReason
{
    Exited,
    DidNotAnswer,
    DidNotMeasure,
    AnsweredWithErrors,
    DidNotStart,
}

/// <summary>The reason why a worker must be replaced. The message has no final period.</summary>
internal sealed record WorkerFailure(WorkerFailureReason Reason, string ErrorMessage, int? ExitStatus = null)
{
    /// <summary>The reason why the daemon is not measuring, as the end of a sentence.</summary>
    public string Problem => Reason == WorkerFailureReason.DidNotStart
        ? "the process that sends the pings could not start: " + ErrorMessage
        : ErrorMessage;
}

/// <summary>
/// Determines the pause before the daemon starts another worker after a failure. The number of attempts is not
/// limited. The pause doubles from 1 second up to 60 seconds, so that a persistent problem does not cause a high load.
/// Each distinct problem is recorded only once, because the following workers usually fail for the same reason.
///
/// The pause and the recorded problems are reset after a worker has run for 5 minutes. Such a worker has completed
/// measurements, because the daemon replaces a worker that delivers no minute for 3 minutes.
/// </summary>
internal sealed class WorkerFailures
{
    // The maximum pause as a multiple of the first one.
    private const int LongestPauseFactor = 60;

    private static readonly TimeSpan ProvenRunningTime = TimeSpan.FromMinutes(5);

    private readonly TimeSpan firstPause;
    private readonly HashSet<string> problems = [];
    private TimeSpan nextPause;

    public WorkerFailures(TimeSpan firstPause)
    {
        this.firstPause = firstPause;
        nextPause = firstPause;
    }

    public static TimeSpan DefaultFirstPause { get; } = TimeSpan.FromSeconds(1);

    /// <summary>
    /// Adds a problem of a worker that ran for <paramref name="runningTime"/>. Returns the pause before the next
    /// start, and whether the problem is new and must be recorded.
    /// </summary>
    public (TimeSpan Pause, bool IsNew) Add(string problem, TimeSpan runningTime)
    {
        if (runningTime >= ProvenRunningTime)
        {
            problems.Clear();
            nextPause = firstPause;
        }

        TimeSpan pause = nextPause;
        TimeSpan longestPause = firstPause * LongestPauseFactor;
        nextPause = pause * 2 < longestPause ? pause * 2 : longestPause;
        return (pause, problems.Add(problem));
    }
}
