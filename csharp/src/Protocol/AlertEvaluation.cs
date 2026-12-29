using System.Diagnostics.CodeAnalysis;

namespace Deribad.Protocol;

/// <summary>The arguments of <c>alerts.evaluate</c>.</summary>
internal sealed record EvaluateArguments
{
    public required IReadOnlyList<RequestedEvaluation> Evaluations { get; init; }
}

/// <summary>An alert that the worker compares with the latest minutes of a target.</summary>
internal sealed record RequestedEvaluation
{
    public required string AlertName { get; init; }

    public required IReadOnlyList<HistoryMinute> Minutes { get; init; }

    /// <summary>True if <see cref="Minutes"/> contains all minutes since the start of the measurement.</summary>
    public required bool CompleteSinceStart { get; init; }
}

/// <summary>A minute in the history of a target.</summary>
internal sealed record HistoryMinute
{
    public required long StartUnixSeconds { get; init; }

    public required double MeasuredSeconds { get; init; }

    public required int Sent { get; init; }

    public required int Lost { get; init; }

    public required int NotSent { get; init; }

    public required double? LossPercent { get; init; }

    public required double? MedianMilliseconds { get; init; }
}

/// <summary>
/// The result of <c>alerts.evaluate</c>. The evaluations have the order of the alerts in the request.
/// </summary>
internal sealed record AlertEvaluations
{
    [AllowNull]
    public required IReadOnlyList<AlertEvaluation> Evaluations { get; init => field = value ?? []; }
}

/// <summary>
/// The result of <c>alerts.evaluate</c> for one alert.
/// <see cref="PatternCouldMatchWithEarlierMinutes"/> is true if the pattern matches, or if it could match depending
/// on the unknown minutes before the first one.
/// </summary>
internal sealed record AlertEvaluation
{
    public required bool PatternMatches { get; init; }

    public required bool PatternCouldMatchWithEarlierMinutes { get; init; }
}
