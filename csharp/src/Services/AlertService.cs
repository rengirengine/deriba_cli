using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Alerts;
using Deribad.Api;
using Deribad.Events;
using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Evaluates the alerts after each minute and delivers the notifications. <see cref="TrackedAlerts"/> contains the
/// rules. The worker compares the patterns with the minutes (<c>alerts.evaluate</c>), so <c>deriba alerts test</c> and
/// the daemon use the same code.
///
/// The service saves its state with <see cref="AlertStateFile"/> and restores it at the first configuration. At that
/// time, the worker has locked the data directory, which means that the previous daemon has saved its last minute.
///
/// The daemon can receive the minutes of several days at once, for example after the worker could not read the disk.
/// The service saves its state once for all minutes of a response. The daemon requests the next records only after the
/// service has handled the current ones, which limits the memory use.
///
/// All notifications of a minute are delivered together, because the desktop shows one notification for all of them
/// (see <see cref="DeliveryService"/>). Each alert has its own event.
///
/// A notification about the start of a problem names the cause, such as "The problem is in your Wi-Fi connection." The
/// worker determines it with the code of <c>deriba diagnose</c>.
/// </summary>
/// <param name="stateDirectory">The directory for the saved state.</param>
/// <param name="evaluate">Evaluates the patterns (<see cref="WorkerRequests.EvaluateAlertsAsync"/>).</param>
/// <param name="findPlaceOfProblem">Names the cause (<see cref="WorkerRequests.PlaceOfProblemAsync"/>).</param>
/// <param name="deliveries">Delivers the notifications.</param>
/// <param name="recordEvent">Records an event (<see cref="EventLog.RecordAsync"/>).</param>
internal sealed class AlertService(
    string stateDirectory,
    Func<IReadOnlyList<RequestedEvaluation>, Task<IReadOnlyList<PatternOutcome>>> evaluate,
    Func<Task<string?>> findPlaceOfProblem,
    DeliveryService deliveries,
    Func<RecorderEvent, Task> recordEvent) : MailboxService
{
    // Alerts are not evaluated for a minute that ended longer ago than this. The computer was asleep in the meantime,
    // and a notification would arrive too late.
    private const int LongestDelaySeconds = 5 * 60;

    // The service does not respond to calls while it waits for the worker, which has 5 seconds to evaluate the alerts
    // and 2 seconds to determine the place of a problem. The commands wait up to 10 seconds for the response of the
    // API.
    private static readonly TimeSpan CallTimeout = TimeSpan.FromSeconds(9);

    private readonly string statePath = AlertStateFile.PathIn(stateDirectory);

    // These fields are null before the first configuration.
    private TrackedAlerts? tracked;
    private MailSettings? mailSettings;

    // True after a failed save, so that repeated failures are recorded only once.
    private bool savingFails;

    /// <summary>
    /// This is longer than the time in which the worker must evaluate the alerts. The supervisor could otherwise not
    /// restart the service while the worker does not respond.
    /// </summary>
    public override TimeSpan StopLimit => TimeSpan.FromSeconds(10);

    /// <summary>
    /// Sets the alerts and targets of a loaded configuration (see <see cref="TrackedAlerts.Configure"/>).
    ///
    /// The call has no timeout, because the service first handles the minutes that it has already received. The worker
    /// can take several seconds for each evaluation.
    /// </summary>
    public Task ConfigureAsync(LoadedConfiguration configuration)
    {
        return CallAsync(async () =>
        {
            TrackedAlerts previous = tracked ?? await LoadSavedStateAsync();
            TrackedAlerts.Change change = previous.Configure(configuration, Clock.NowUnixSeconds);
            await ApplyAsync(change);

            // These notifications belong to alerts of the previous configuration. If the user removed the alerts
            // together with the mail settings, the emails can be sent only with the previous settings.
            Deliver(change.Deliveries, mailSettings ?? configuration.Mail);
            mailSettings = configuration.Mail;
            await SaveAsync();
            return true;
        });
    }

    /// <summary>
    /// Evaluates the alerts after each of the minutes, which must be sorted from the oldest to the latest. The task
    /// completes after the service has handled the minutes and saved its state.
    /// </summary>
    public Task HandleMinutesAsync(IReadOnlyList<MinuteRecord> minutes)
    {
        return CallAsync(async () =>
        {
            foreach (MinuteRecord minute in minutes)
            {
                await HandleMinuteAsync(minute);
            }

            if (minutes.Count > 0)
            {
                await SaveAsync();
            }

            return true;
        });
    }

    /// <summary>Returns the active alerts of each target by target identifier, sorted by alert name.</summary>
    public async Task<IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>>> ActiveAlertsAsync()
    {
        TrackedAlerts current = await CallAsync(() => Task.FromResult(tracked!)).WaitAsync(CallTimeout);
        return current.ActiveAlertsByTarget();
    }

    /// <summary>
    /// Sends one test notification to each recipient of the alert <paramref name="alertName"/>, or of all alerts if it
    /// is null, and returns the results. Each delivery is recorded as an <c>alert_tested</c> event. The recipients are
    /// those in the <c>to</c> list of the alert and the <c>alertee</c> recipients of the targets that use it. Alerts
    /// that no target uses are skipped.
    ///
    /// Throws a <see cref="RequestRefusedException"/> if the configuration does not define the alert or no target uses
    /// it.
    /// </summary>
    public async Task<IReadOnlyList<TestDelivery>> TestAsync(string? alertName)
    {
        (TrackedAlerts current, MailSettings settings) =
            await CallAsync(() => Task.FromResult((tracked!, mailSettings!))).WaitAsync(CallTimeout);

        // The service continues to evaluate minutes during the deliveries.
        return await Task.WhenAll(current.TestNotifications(alertName, Clock.NowUnixSeconds)
            .Select(test => RunTestAsync(test, settings)));
    }

    protected override Task InitializeAsync(CancellationToken cancellationToken)
    {
        tracked = null;
        mailSettings = null;
        savingFails = false;
        return Task.CompletedTask;
    }

    private async Task<TrackedAlerts> LoadSavedStateAsync()
    {
        if (AlertStateFile.TryLoad(statePath, out TrackedAlerts? saved, out string? errorMessage))
        {
            return saved;
        }

        await recordEvent(new RecorderEvent(
            "alert_state_not_restored",
            "The recorder could not restore the active alerts and the results of the latest minutes from before its " +
            $"restart, because it {errorMessage}. Deriba may notify you again about alerts that are still active."));

        return new TrackedAlerts();
    }

    private async Task HandleMinuteAsync(MinuteRecord minute)
    {
        tracked = tracked!.PutMinute(minute);

        if (Clock.NowUnixSeconds - minute.EndUnixSeconds > LongestDelaySeconds)
        {
            return;
        }

        IReadOnlyList<(AlertOfTarget Alert, RequestedEvaluation Evaluation)> evaluations =
            tracked.EvaluationsFor(minute);

        if (evaluations.Count == 0)
        {
            return;
        }

        IReadOnlyList<PatternOutcome> outcomes;

        try
        {
            outcomes = await evaluate([.. evaluations.Select(evaluation => evaluation.Evaluation)]);
        }
        catch (WorkerException error)
        {
            // The service manager sends the stop signal to the worker and the daemon simultaneously, so this error is
            // expected during a stop.
            if (error.Kind != WorkerException.Stopping)
            {
                await RecordNotEvaluatedAsync(minute, error.Message);
            }

            return;
        }

        if (outcomes.Count != evaluations.Count)
        {
            string returned = Text.DescribeCount(outcomes.Count, "evaluation", "evaluations");

            await RecordNotEvaluatedAsync(
                minute, $"the process that sends the pings returned {returned} instead of {evaluations.Count}");

            return;
        }

        TrackedAlerts.Change change = tracked.ApplyOutcomes(
            evaluations.Zip(outcomes, (evaluation, outcome) => (evaluation.Alert, outcome)), minute.EndUnixSeconds);

        // The events are recorded first, because the worker can take some time to determine the cause of a problem.
        await ApplyAsync(change);
        Deliver(await NamePlaceAsync(change.Deliveries), mailSettings!);
    }

    private Task RecordNotEvaluatedAsync(MinuteRecord minute, string problem)
    {
        return recordEvent(new RecorderEvent(
            "alerts_not_evaluated",
            $"The recorder could not compare the latest minute with the patterns of the alerts: {problem}.")
        {
            OccurredAtUnixSeconds = minute.EndUnixSeconds,
        });
    }

    private async Task ApplyAsync(TrackedAlerts.Change change)
    {
        tracked = change.State;

        foreach (RecorderEvent recorderEvent in change.Events)
        {
            await recordEvent(recorderEvent);
        }
    }

    private void Deliver(IReadOnlyList<AlertDelivery> alertDeliveries, MailSettings settings)
    {
        if (alertDeliveries.Count > 0)
        {
            deliveries.Deliver(alertDeliveries, settings);
        }
    }

    // Adds the cause of the problem to the notifications about its start, if the worker can determine it.
    private async Task<IReadOnlyList<AlertDelivery>> NamePlaceAsync(IReadOnlyList<AlertDelivery> alertDeliveries)
    {
        if (!alertDeliveries.Any(StartsProblem))
        {
            return alertDeliveries;
        }

        string? place;

        try
        {
            place = await findPlaceOfProblem();
        }
        catch (WorkerException)
        {
            return alertDeliveries;
        }

        return
        [
            .. alertDeliveries.Select(delivery => StartsProblem(delivery)
                ? delivery with { Notification = delivery.Notification with { Place = place } }
                : delivery),
        ];
    }

    private static bool StartsProblem(AlertDelivery delivery)
    {
        return delivery.Notification.Transition is AlertTransition.Raised or AlertTransition.Matched;
    }

    private async Task SaveAsync()
    {
        string? errorMessage = AlertStateFile.Save(statePath, tracked!);

        if (errorMessage is not null && !savingFails)
        {
            await recordEvent(new RecorderEvent(
                "alert_state_not_saved",
                "The recorder could not save the active alerts and the results of the latest minutes, because it " +
                $"{errorMessage}. If the recorder restarts before it can save them, Deriba may notify you again " +
                "about alerts that are still active."));
        }

        savingFails = errorMessage is not null;
    }

    private async Task<TestDelivery> RunTestAsync(TestNotification test, MailSettings settings)
    {
        DeliveryResult result = await deliveries.DeliverTestAsync(test, settings);

        var delivery = new TestDelivery
        {
            AlertName = test.Notification.AlertName,
            TargetIdentifier = test.Notification.TargetIdentifier,
            Recipient = test.Recipient.WrittenForm,
            RecipientKind = test.Recipient.RecipientKind,
            Succeeded = result.ErrorMessage is null,
            ErrorMessage = result.ErrorMessage,
            DurationMilliseconds = result.DurationMilliseconds,
        };

        string subject = $"the test message of the alert {delivery.AlertName} for {delivery.TargetIdentifier}";
        string recipient = Notifier.DescribeRecipient(test.Recipient);

        string description = result.ErrorMessage is null
            ? $"The recorder sent {subject} to {recipient}."
            : $"The recorder could not send {subject} to {recipient}: {result.ErrorMessage}.";

        JsonObject details = JsonSerializer.SerializeToNode(delivery, Json.Types.TestDelivery)!.AsObject();
        details.Remove("duration_milliseconds");
        await recordEvent(new RecorderEvent("alert_tested", description, details));
        return delivery;
    }
}
