using System.Collections.Immutable;
using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>An alert of a target.</summary>
internal readonly record struct AlertOfTarget(string TargetIdentifier, string AlertName);

/// <summary>An active alert in the status, with the end of the minute that triggered it.</summary>
internal sealed record ActiveAlert(string AlertName, long RaisedAtUnixSeconds);

/// <summary>A notification and its recipients.</summary>
internal sealed record AlertDelivery(Notification Notification, IReadOnlyList<Recipient> Recipients);

/// <summary>
/// Contains the alerts and targets of the configuration, the active alerts and the latest minutes of the targets. The
/// methods apply a new configuration or a further minute. They return the events to record and the notifications to
/// deliver, which <see cref="Services.AlertService"/> then processes.
///
/// If the measurement method of a target changes, its history is deleted, because the earlier minutes are not
/// comparable. A new configuration clears the active alerts of such a target and the alerts that a target no longer
/// uses. Each of them causes an <c>alert_cleared</c> event. The recipients of edge-triggered alerts are also notified,
/// so that alert programs receive the argument 0.
/// </summary>
internal sealed record TrackedAlerts
{
    /// <summary>
    /// The result of a change: the new state, the events to record and the notifications to deliver.
    /// </summary>
    public sealed record Change(
        TrackedAlerts State, IReadOnlyList<RecorderEvent> Events, IReadOnlyList<AlertDelivery> Deliveries);

    /// <summary>
    /// The targets with alerts by identifier. Before the first configuration, this is the saved state.
    /// </summary>
    public ImmutableDictionary<string, History> Histories { get; init; } = ImmutableDictionary<string, History>.Empty;

    /// <summary>
    /// The Unix time at which each active alert was raised. Before the first configuration, this is the saved state.
    /// </summary>
    public ImmutableDictionary<AlertOfTarget, long> ActiveAlerts { get; init; } =
        ImmutableDictionary<AlertOfTarget, long>.Empty;

    // The configured alerts and targets in the order of the configuration.
    private IReadOnlyList<Alert> Alerts { get; init; } = [];

    private IReadOnlyList<Target> Targets { get; init; } = [];

    /// <summary>
    /// Applies a loaded configuration. A target keeps its history and its active alerts if its measurement method is
    /// unchanged. Returns the events and the notifications for the cleared alerts.
    /// </summary>
    public Change Configure(LoadedConfiguration configuration, long nowUnixSeconds)
    {
        List<RecorderEvent> events = [];
        List<AlertDelivery> deliveries = [];
        ImmutableDictionary<AlertOfTarget, long> activeAlerts = ActiveAlerts;

        foreach ((AlertOfTarget alertOfTarget, long raisedAt) in InOrder(ActiveAlerts))
        {
            if (FindClearingReason(configuration, alertOfTarget) is { } reason)
            {
                // The cleared alerts are described with the previous configuration, because the new one may not contain
                // them.
                (RecorderEvent cleared, AlertDelivery? delivery) = End(alertOfTarget, raisedAt, reason, nowUnixSeconds);
                events.Add(cleared);
                deliveries.AddRange(delivery is null ? [] : [delivery]);
                activeAlerts = activeAlerts.Remove(alertOfTarget);
            }
        }

        var configured = new TrackedAlerts
        {
            Alerts = configuration.Alerts,
            Targets = configuration.Targets,
            Histories = HistoriesFor(configuration),
            ActiveAlerts = activeAlerts,
        };

        return new Change(configured, events, deliveries);
    }

    /// <summary>
    /// Adds a minute to the histories of its targets.
    ///
    /// The results of a target are ignored if less than half of the minute was measured, as before and after a sleep of
    /// the computer. The history then has a gap, and a short sleep does not clear an alert.
    /// </summary>
    public TrackedAlerts PutMinute(MinuteRecord minute)
    {
        return this with
        {
            Histories = Histories.SetItems(KnownResults(minute)
                .Where(results => Histories.ContainsKey(results.TargetIdentifier))
                .Select(results => KeyValuePair.Create(
                    results.TargetIdentifier,
                    Histories[results.TargetIdentifier].PutMinute(minute.StartUnixSeconds, results)))),
        };
    }

    /// <summary>
    /// Returns the evaluations for a minute that <see cref="PutMinute"/> has already added.
    /// </summary>
    public IReadOnlyList<(AlertOfTarget Alert, RequestedEvaluation Evaluation)> EvaluationsFor(MinuteRecord minute)
    {
        HashSet<string> knownTargets = [.. KnownResults(minute).Select(results => results.TargetIdentifier)];

        return
        [
            .. from target in Targets
               where knownTargets.Contains(target.TargetIdentifier)
               from alertName in target.AlertNames
               let history = Histories[target.TargetIdentifier]
               select (new AlertOfTarget(target.TargetIdentifier, alertName), new RequestedEvaluation
               {
                   AlertName = alertName,
                   Minutes = history.Minutes,
                   CompleteSinceStart = history.CompleteSinceStart,
               }),
        ];
    }

    /// <summary>
    /// Applies the results of the evaluations of a minute that ended at <paramref name="endUnixSeconds"/>. An active
    /// alert keeps the time at which it was raised.
    /// </summary>
    public Change ApplyOutcomes(
        IEnumerable<(AlertOfTarget Alert, PatternOutcome Outcome)> outcomes, long endUnixSeconds)
    {
        ImmutableDictionary<AlertOfTarget, long> activeAlerts = ActiveAlerts;
        List<RecorderEvent> events = [];
        List<AlertDelivery> deliveries = [];

        foreach ((AlertOfTarget alertOfTarget, PatternOutcome outcome) in outcomes)
        {
            Alert alert = Alerts.First(alert => alert.AlertName == alertOfTarget.AlertName);
            Target target = Targets.First(target => target.TargetIdentifier == alertOfTarget.TargetIdentifier);
            bool wasActive = activeAlerts.TryGetValue(alertOfTarget, out long raisedAt);

            (bool isActive, AlertTransition? transition) =
                AlertRules.Evaluate(wasActive, outcome, alert.EdgeTriggered);

            if (transition is { } happened)
            {
                Notification notification = CreateNotification(alert, target, happened, endUnixSeconds) with
                {
                    ActiveSinceUnixSeconds = wasActive ? raisedAt : null,
                };

                var delivery = new AlertDelivery(notification, RecipientsOf(alert, target));
                deliveries.Add(delivery);
                events.Add(CreateEvent(delivery));
            }

            if (!isActive)
            {
                activeAlerts = activeAlerts.Remove(alertOfTarget);
            }
            else if (!wasActive)
            {
                activeAlerts = activeAlerts.Add(alertOfTarget, endUnixSeconds);
            }
        }

        return new Change(this with { ActiveAlerts = activeAlerts }, events, deliveries);
    }

    /// <summary>Returns the active alerts of each target, sorted by alert name.</summary>
    public IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>> ActiveAlertsByTarget()
    {
        return InOrder(ActiveAlerts)
            .GroupBy(active => active.Key.TargetIdentifier)
            .ToDictionary(
                target => target.Key,
                IReadOnlyList<ActiveAlert> (target) =>
                    [.. target.Select(active => new ActiveAlert(active.Key.AlertName, active.Value))]);
    }

    /// <summary>
    /// Returns the test notifications of the alert <paramref name="alertName"/>, or of all alerts if it is null (see
    /// <see cref="AlertTest.ChooseRecipients"/>).
    /// </summary>
    public IReadOnlyList<TestNotification> TestNotifications(string? alertName, long nowUnixSeconds)
    {
        return
        [
            .. AlertTest.ChooseRecipients(Alerts, Targets, alertName).Select(choice => new TestNotification(
                CreateNotification(choice.Alert, choice.Target, AlertTransition.Raised, nowUnixSeconds) with
                {
                    IsTest = true,
                },
                choice.Recipient)),
        ];
    }

    /// <summary>Sorts the alerts by target and name, so that their order does not change between two runs.</summary>
    public static IEnumerable<KeyValuePair<AlertOfTarget, long>> InOrder(
        ImmutableDictionary<AlertOfTarget, long> activeAlerts)
    {
        return activeAlerts
            .OrderBy(active => active.Key.TargetIdentifier, StringComparer.Ordinal)
            .ThenBy(active => active.Key.AlertName, StringComparer.Ordinal);
    }

    private ImmutableDictionary<string, History> HistoriesFor(LoadedConfiguration configuration)
    {
        return configuration.Targets
            .Where(target => target.AlertNames.Count > 0)
            .ToImmutableDictionary(target => target.TargetIdentifier, target =>
            {
                int capacity = History.CapacityFor(target, configuration.Alerts);
                return FindHistory(target)?.WithCapacity(capacity) ?? new History(target.Method, capacity);
            });
    }

    // Returns null if the target has no history or its measurement method has changed.
    private History? FindHistory(Target target)
    {
        History? history = Histories.GetValueOrDefault(target.TargetIdentifier);
        return history?.Method == target.Method ? history : null;
    }

    // Returns the reason why the new configuration clears an active alert, or null if the alert remains active.
    private ClearingReason? FindClearingReason(LoadedConfiguration configuration, AlertOfTarget alertOfTarget)
    {
        Target? target = configuration.Targets.FirstOrDefault(
            target => target.TargetIdentifier == alertOfTarget.TargetIdentifier);

        if (target is null || !target.AlertNames.Contains(alertOfTarget.AlertName))
        {
            return ClearingReason.RemovedFromConfiguration;
        }

        return FindHistory(target) is null ? ClearingReason.TargetChanged : null;
    }

    // Returns the event and the notification for an alert that a new configuration clears. Only edge-triggered alerts
    // have a notification. For an alert from the saved state, the previous configuration is unknown, and the event
    // contains no recipients.
    private (RecorderEvent Event, AlertDelivery? Delivery) End(
        AlertOfTarget alertOfTarget, long raisedAtUnixSeconds, ClearingReason reason, long nowUnixSeconds)
    {
        Alert? alert = Alerts.FirstOrDefault(alert => alert.AlertName == alertOfTarget.AlertName);
        Target? target = Targets.FirstOrDefault(target => target.TargetIdentifier == alertOfTarget.TargetIdentifier);
        string reasonName = JsonNamingPolicy.SnakeCaseLower.ConvertName(reason.ToString());

        if (alert is null || target is null)
        {
            string description =
                $"The alert {alertOfTarget.AlertName} ended for {alertOfTarget.TargetIdentifier}. " +
                Notification.DescribeClearingReason(reason, alertOfTarget.TargetIdentifier);

            return (new RecorderEvent("alert_cleared", description, new JsonObject
            {
                ["target_identifier"] = alertOfTarget.TargetIdentifier,
                ["alert_name"] = alertOfTarget.AlertName,
                ["recipients"] = new JsonArray(),
                ["recipient_count"] = 0,
                ["reason"] = reasonName,
            }), null);
        }

        Notification notification = CreateNotification(alert, target, AlertTransition.Cleared, nowUnixSeconds) with
        {
            ClearingReason = reason,
            ActiveSinceUnixSeconds = raisedAtUnixSeconds,
        };

        var delivery = new AlertDelivery(notification, RecipientsOf(alert, target));
        RecorderEvent cleared = CreateEvent(delivery);
        cleared.Details!["reason"] = reasonName;
        return (cleared, alert.EdgeTriggered ? delivery : null);
    }

    // Returns the results that cover at least half of the minute.
    private static IEnumerable<TargetMinute> KnownResults(MinuteRecord minute)
    {
        return minute.Targets.Where(results => results.MeasuredSeconds >= Clock.MinuteSeconds / 2.0);
    }

    // Returns the recipients in the `to` list of the alert and in the `alertee` setting of the target. A recipient in
    // both lists receives one notification.
    private static IReadOnlyList<Recipient> RecipientsOf(Alert alert, Target target)
    {
        return [.. alert.RecipientList.Concat(target.AdditionalRecipients).Distinct()];
    }

    private Notification CreateNotification(
        Alert alert, Target target, AlertTransition transition, long occurredAtUnixSeconds)
    {
        History history = Histories[target.TargetIdentifier];

        return new Notification
        {
            AlertName = alert.AlertName,
            AlertType = alert.AlertType,
            Transition = transition,
            TargetIdentifier = target.TargetIdentifier,
            Host = target.Host,
            Address = history.Address,
            Pattern = alert.Pattern,
            PatternExplanation = alert.PatternExplanation,
            Comment = alert.Comment,
            LossPercentHistory = [.. history.Minutes.Select(minute => minute.LossPercent)],
            MedianMillisecondsHistory = [.. history.Minutes.Select(minute => minute.MedianMilliseconds)],
            OccurredAtUnixSeconds = occurredAtUnixSeconds,
            EdgeTriggered = alert.EdgeTriggered,
        };
    }

    // Returns the alert_raised, alert_cleared or alert_matched event of a notification.
    private static RecorderEvent CreateEvent(AlertDelivery delivery)
    {
        Notification notification = delivery.Notification;

        string kind = notification.Transition switch
        {
            AlertTransition.Raised => "alert_raised",
            AlertTransition.Cleared => "alert_cleared",
            _ => "alert_matched",
        };

        return new RecorderEvent(kind, notification.EventDescription, new JsonObject
        {
            ["target_identifier"] = notification.TargetIdentifier,
            ["alert_name"] = notification.AlertName,
            ["recipients"] = Json.ToArray(delivery.Recipients.Select(recipient => recipient.WrittenForm)),
            ["recipient_count"] = delivery.Recipients.Count,
        })
        {
            OccurredAtUnixSeconds = notification.OccurredAtUnixSeconds,
        };
    }
}
