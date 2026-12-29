using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>
/// The result of comparing the pattern of an alert with the latest minutes. It is undecided when minutes are missing
/// and the pattern could match if they were known.
/// </summary>
internal enum PatternOutcome
{
    Matches,
    DoesNotMatch,
    Undecided,
}

/// <summary>The reason for a notification about an alert.</summary>
internal enum AlertTransition
{
    Raised,
    Cleared,
    Matched,
}

/// <summary>
/// Computes the state of an alert from the result of comparing its pattern with the latest minutes.
///
/// An edge-triggered alert sends one notification when it is raised and another when it is cleared. Other alerts send a
/// notification after each minute in which the pattern matches, as in SmokePing.
///
/// Minutes are missing after the computer slept or was offline, and after the daemon was stopped. An undecided result
/// leaves the alert unchanged. Otherwise, the daemon would clear an active alert after each sleep and raise it again a
/// few minutes later.
/// </summary>
internal static class AlertRules
{
    /// <summary>Converts the response of the worker to an outcome.</summary>
    public static PatternOutcome OutcomeOf(AlertEvaluation evaluation)
    {
        if (evaluation.PatternMatches)
        {
            return PatternOutcome.Matches;
        }

        return evaluation.PatternCouldMatchWithEarlierMinutes ? PatternOutcome.Undecided : PatternOutcome.DoesNotMatch;
    }

    /// <summary>
    /// Returns whether the alert is now active, and the notification to send or null. <paramref name="wasActive"/> is
    /// the state before this evaluation.
    /// </summary>
    public static (bool IsActive, AlertTransition? Transition) Evaluate(
        bool wasActive, PatternOutcome outcome, bool edgeTriggered)
    {
        return (outcome, edgeTriggered) switch
        {
            (PatternOutcome.Undecided, _) => (wasActive, null),
            (PatternOutcome.Matches, true) => (true, wasActive ? null : AlertTransition.Raised),
            (PatternOutcome.Matches, false) => (true, AlertTransition.Matched),
            (_, true) => (false, wasActive ? AlertTransition.Cleared : null),
            _ => (false, null),
        };
    }
}
