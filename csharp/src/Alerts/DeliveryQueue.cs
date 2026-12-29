using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>The outcome of a delivery. The error message is null after a success.</summary>
internal sealed record DeliveryResult(string? ErrorMessage, long DurationMilliseconds);

/// <summary>A notification for one recipient.</summary>
internal sealed record Delivery(Notification Notification, Recipient Recipient, MailSettings MailSettings)
{
    /// <summary>
    /// Receives the result of a test delivery. It is null for other deliveries, which nobody waits for.
    /// </summary>
    public TaskCompletionSource<DeliveryResult>? Answer { get; init; }
}

/// <summary>
/// Determines the order in which <see cref="Services.DeliveryService"/> delivers notifications.
///
/// Deliveries start in the order in which they were added. At most 8 run simultaneously, because each one uses open
/// files, and launchd limits the daemon to 256.
///
/// Only one desktop notification is delivered at a time, including tests. Before the first one, macOS asks the user for
/// permission. It rejects all others until the user has responded.
///
/// Only one delivery runs at a time for the same alert, target and recipient. Otherwise, the notification that an alert
/// was cleared could arrive before the one that it was raised, and an alert program would consider the alert active. A
/// new delivery replaces a waiting one with the same alert, target and recipient, because the earlier notification is
/// outdated.
///
/// A problem of the connection often raises the alerts of several targets simultaneously. Therefore, all notifications
/// that wait for the desktop are combined into one (see <see cref="Notification.Combine"/>). Emails and alert programs
/// receive each alert separately, as in SmokePing.
/// </summary>
internal sealed class DeliveryQueue
{
    private const int MaximumRunning = 8;

    private static readonly object DesktopKey = new();

    // Sorted by the order of the start.
    private readonly List<Delivery> waiting = [];

    // Deliveries with the same key must not run simultaneously.
    private readonly HashSet<object> runningKeys = [];

    public IReadOnlyList<Delivery> Waiting => waiting;

    /// <summary>
    /// Adds the deliveries of notifications of the same minute. Desktop notifications are added first, because they do
    /// not need the network. Other deliveries often block while the network is unavailable.
    /// </summary>
    public void AddAll(IEnumerable<AlertDelivery> alertDeliveries, MailSettings mailSettings)
    {
        IEnumerable<Delivery> deliveries = alertDeliveries
            .SelectMany(alert => alert.Recipients.Select(
                recipient => new Delivery(alert.Notification, recipient, mailSettings)))
            .OrderBy(delivery => delivery.Recipient.RecipientKind != RecipientKind.DesktopNotification);

        foreach (Delivery delivery in deliveries)
        {
            Add(delivery);
        }
    }

    /// <summary>Adds a delivery or combines it with a waiting one that has the same key.</summary>
    public void Add(Delivery delivery)
    {
        int position = waiting.FindIndex(other => CombiningKey(other).Equals(CombiningKey(delivery)));

        if (position < 0)
        {
            waiting.Add(delivery);
        }
        else
        {
            waiting[position] = delivery with
            {
                Notification = Notification.Combine(waiting[position].Notification, delivery.Notification),
            };
        }
    }

    /// <summary>
    /// Removes the next delivery that can start from the queue and returns it, or null if none can start now.
    /// </summary>
    public Delivery? StartNext()
    {
        int position = waiting.FindIndex(delivery => !runningKeys.Contains(RunningKey(delivery)));

        if (position < 0 || runningKeys.Count == MaximumRunning)
        {
            return null;
        }

        Delivery next = waiting[position];
        waiting.RemoveAt(position);
        runningKeys.Add(RunningKey(next));
        return next;
    }

    /// <summary>
    /// Removes the key of a completed delivery, so that the next one with this key can start.
    /// </summary>
    public void Finish(Delivery delivery)
    {
        runningKeys.Remove(RunningKey(delivery));
    }

    // Deliveries with the same key are combined while they wait. Each test delivery has its own key, because its caller
    // waits for the result.
    private static object CombiningKey(Delivery delivery)
    {
        return delivery.Answer ?? RunningKey(delivery);
    }

    private static object RunningKey(Delivery delivery)
    {
        if (delivery.Recipient.RecipientKind == RecipientKind.DesktopNotification)
        {
            return DesktopKey;
        }

        return delivery.Answer ?? (object)(
            delivery.Notification.AlertName, delivery.Notification.TargetIdentifier, delivery.Recipient);
    }
}
