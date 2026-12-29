using Deribad.Alerts;
using Deribad.Protocol;

namespace Deribad.Tests;

[TestClass]
public sealed class AlertRulesTests
{
    [TestMethod]
    public void Edge_triggered_alerts_notify_when_raised_and_when_cleared_and_not_in_between()
    {
        const bool EdgeTriggered = true;
        AssertChange(false, PatternOutcome.Matches, EdgeTriggered, isActive: true, AlertTransition.Raised);
        AssertChange(true, PatternOutcome.Matches, EdgeTriggered, isActive: true, null);
        AssertChange(true, PatternOutcome.DoesNotMatch, EdgeTriggered, isActive: false, AlertTransition.Cleared);
        AssertChange(false, PatternOutcome.DoesNotMatch, EdgeTriggered, isActive: false, null);
    }

    [TestMethod]
    public void Other_alerts_notify_after_every_matching_minute_as_in_SmokePing()
    {
        const bool EdgeTriggered = false;
        AssertChange(false, PatternOutcome.Matches, EdgeTriggered, isActive: true, AlertTransition.Matched);
        AssertChange(true, PatternOutcome.Matches, EdgeTriggered, isActive: true, AlertTransition.Matched);
        AssertChange(true, PatternOutcome.DoesNotMatch, EdgeTriggered, isActive: false, null);
        AssertChange(false, PatternOutcome.DoesNotMatch, EdgeTriggered, isActive: false, null);
    }

    [TestMethod]
    [DataRow(true, true)]
    [DataRow(true, false)]
    [DataRow(false, true)]
    [DataRow(false, false)]
    public void An_undecided_evaluation_after_a_gap_leaves_every_alert_as_it_is(bool wasActive, bool edgeTriggered)
    {
        AssertChange(wasActive, PatternOutcome.Undecided, edgeTriggered, isActive: wasActive, null);
    }

    [TestMethod]
    public void The_two_answers_of_the_worker_give_the_outcome()
    {
        Assert.AreEqual(PatternOutcome.Matches, OutcomeOf(matches: true, couldMatch: true));
        Assert.AreEqual(PatternOutcome.Undecided, OutcomeOf(matches: false, couldMatch: true));
        Assert.AreEqual(PatternOutcome.DoesNotMatch, OutcomeOf(matches: false, couldMatch: false));
    }

    private static void AssertChange(
        bool wasActive, PatternOutcome outcome, bool edgeTriggered, bool isActive, AlertTransition? transition)
    {
        Assert.AreEqual((isActive, transition), AlertRules.Evaluate(wasActive, outcome, edgeTriggered));
    }

    private static PatternOutcome OutcomeOf(bool matches, bool couldMatch)
    {
        return AlertRules.OutcomeOf(
            new AlertEvaluation { PatternMatches = matches, PatternCouldMatchWithEarlierMinutes = couldMatch });
    }
}
