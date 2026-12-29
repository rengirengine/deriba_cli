using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>A test notification for one recipient.</summary>
internal sealed record TestNotification(Notification Notification, Recipient Recipient);

/// <summary>Selects the recipients of POST /v1/alerts/test.</summary>
internal static class AlertTest
{
    /// <summary>
    /// Returns each distinct recipient of the alert <paramref name="alertName"/>, or of every alert if it is null. For
    /// the recipients in the <c>to</c> list of an alert, the target is the first one that uses the alert. For an
    /// <c>alertee</c> recipient, it is the target that defines the recipient. Alerts that no target uses are skipped.
    ///
    /// Throws a <see cref="RequestRefusedException"/> if the configuration does not define the alert or no target uses
    /// it.
    /// </summary>
    public static IReadOnlyList<(Alert Alert, Target Target, Recipient Recipient)> ChooseRecipients(
        IReadOnlyList<Alert> alerts, IReadOnlyList<Target> targets, string? alertName)
    {
        if (alertName is null)
        {
            return [.. alerts.SelectMany(alert => RecipientsOf(alert, targets))];
        }

        Alert alert = alerts.FirstOrDefault(alert => alert.AlertName == alertName)
            ?? throw new RequestRefusedException(
                StatusCodes.Status404NotFound,
                $"unknown alert {Json.Quote(alertName)}. {DescribeKnownAlerts(alerts)}");

        return targets.Any(target => target.AlertNames.Contains(alertName))
            ? [.. RecipientsOf(alert, targets)]
            : throw new RequestRefusedException(
                StatusCodes.Status422UnprocessableEntity,
                $"none of the targets uses the alert {Json.Quote(alertName)}. " +
                "Add the name of the alert to the setting \"alerts\" of a target");
    }

    private static IEnumerable<(Alert Alert, Target Target, Recipient Recipient)> RecipientsOf(
        Alert alert, IReadOnlyList<Target> targets)
    {
        Target[] usingTargets = [.. targets.Where(target => target.AlertNames.Contains(alert.AlertName))];

        // The first target is missing if no target uses the alert.
        return usingTargets.Take(1)
            .SelectMany(target => alert.RecipientList.Select(recipient => (alert, target, recipient)))
            .Concat(usingTargets.SelectMany(target =>
                target.AdditionalRecipients.Select(recipient => (alert, target, recipient))))
            .DistinctBy(choice => choice.recipient);
    }

    private static string DescribeKnownAlerts(IReadOnlyList<Alert> alerts)
    {
        string[] names = [.. alerts.Select(alert => Json.Quote(alert.AlertName))];

        return names.Length switch
        {
            0 => "The configuration file does not define any alerts",
            1 => $"The only available alert is {names[0]}",
            _ => $"The available alerts are {Text.JoinWithAnd(names)}",
        };
    }
}
