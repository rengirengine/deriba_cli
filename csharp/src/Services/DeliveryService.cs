using System.Text.Json.Nodes;
using Deribad.Alerts;
using Deribad.Events;
using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Delivers all notifications of the daemon. Several deliveries run simultaneously (see <see cref="Notifier"/>), so a
/// slow mail server does not delay the evaluation of the alerts. <see cref="DeliveryQueue"/> determines when each
/// delivery starts.
///
/// The daemon does not wait for deliveries when it stops. Programs that are already running continue. Notifications
/// that have not started are recorded as failed.
/// </summary>
/// <param name="deliver">
/// Delivers a notification and returns an error message, or null after a success (<see cref="Notifier.DeliverAsync"/>).
/// </param>
/// <param name="recordEvent">Records an event (<see cref="EventLog.RecordAsync"/>).</param>
/// <param name="logger">The daemon log.</param>
internal sealed class DeliveryService(
    Func<Notification, Recipient, MailSettings, Task<string?>> deliver,
    Func<RecorderEvent, Task> recordEvent,
    ILogger logger) : MailboxService
{
    private DeliveryQueue queue = new();

    /// <summary>
    /// Delivers notifications of the same minute in the background. A failed delivery is recorded as an event.
    /// </summary>
    public void Deliver(IReadOnlyList<AlertDelivery> deliveries, MailSettings mailSettings)
    {
        Send(() =>
        {
            queue.AddAll(deliveries, mailSettings);
            StartDeliveries();
            return Task.CompletedTask;
        });
    }

    /// <summary>
    /// Delivers a test notification and returns the result. The call has no timeout, because the delivery can wait for
    /// many others. Each of those has its own time limit.
    /// </summary>
    public Task<DeliveryResult> DeliverTestAsync(TestNotification test, MailSettings mailSettings)
    {
        return CallAsync<DeliveryResult>(answer =>
        {
            queue.Add(new Delivery(test.Notification, test.Recipient, mailSettings) { Answer = answer });
            StartDeliveries();
            return Task.CompletedTask;
        });
    }

    protected override Task InitializeAsync(CancellationToken cancellationToken)
    {
        queue = new DeliveryQueue();
        return Task.CompletedTask;
    }

    protected override async Task TerminateAsync()
    {
        foreach (Delivery delivery in queue.Waiting.Where(delivery => delivery.Answer is null))
        {
            await RecordFailureAsync(delivery, "the recorder stopped before it could start the delivery");
        }
    }

    private void StartDeliveries()
    {
        while (queue.StartNext() is { } delivery)
        {
            _ = Task.Run(() => RunAsync(queue, delivery));
        }
    }

    // The queue is a parameter, because a restart of the service creates another one.
    private async Task RunAsync(DeliveryQueue startedBy, Delivery delivery)
    {
        long startedAt = Clock.MonotonicMilliseconds;
        string? errorMessage;

        try
        {
            errorMessage = await deliver(delivery.Notification, delivery.Recipient, delivery.MailSettings);
        }
        catch (Exception error)
        {
            logger.LogError(error, "The recorder could not deliver a notification because of an internal error.");
            errorMessage = "an internal error prevented the delivery. The details are in the recorder log";
        }

        var result = new DeliveryResult(errorMessage, Clock.MonotonicMilliseconds - startedAt);
        Send(() => FinishAsync(startedBy, delivery, result));
    }

    private async Task FinishAsync(DeliveryQueue startedBy, Delivery delivery, DeliveryResult result)
    {
        if (delivery.Answer is not null)
        {
            delivery.Answer.TrySetResult(result);
        }
        else if (result.ErrorMessage is not null)
        {
            await RecordFailureAsync(delivery, result.ErrorMessage);
        }

        startedBy.Finish(delivery);
        StartDeliveries();
    }

    // For a group of desktop notifications, the event names the first alert. The field notification_count is the size
    // of the group.
    private Task RecordFailureAsync(Delivery delivery, string errorMessage)
    {
        Notification notification = delivery.Notification;

        return recordEvent(new RecorderEvent(
            "notification_failed",
            $"The recorder could not send the notification \"{notification.Title}\" " +
            $"to {Notifier.DescribeRecipient(delivery.Recipient)}: {errorMessage}.",
            new JsonObject
            {
                ["alert_name"] = notification.AlertName,
                ["target_identifier"] = notification.TargetIdentifier,
                ["recipient"] = delivery.Recipient.WrittenForm,
                ["notification_count"] = 1 + notification.GroupedWith.Count,
            }));
    }
}
