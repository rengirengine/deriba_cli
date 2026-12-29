using System.Text.Json.Nodes;
using Deribad.Events;

namespace Deribad.Services;

/// <summary>
/// Records the start and the stop of the daemon as the events <c>daemon_started</c> and <c>daemon_stopped</c>.
///
/// The service starts directly after <see cref="EventLog"/> and therefore stops after all other services that record
/// events. This order makes <c>daemon_stopped</c> the last event of a run. If the log ends with a different event, the
/// next daemon reports that the previous one was killed or that the computer lost power.
///
/// The start is prepared after the worker has locked the data directory. At that time, the worker of the previous
/// daemon has exited, and that daemon records its stop a few milliseconds later. The start is recorded after the daemon
/// has opened its socket. A daemon that cannot open its socket therefore records neither a start nor a stop.
/// </summary>
internal sealed class RunEvents(EventLog eventLog, string eventLogPath, CancellationToken stopRequested)
    : MailboxService
{
    // The start waits up to half a second for the previous daemon to record its stop.
    private const int StopCheckCount = 10;
    private static readonly TimeSpan StopCheckInterval = TimeSpan.FromMilliseconds(50);

    private RecorderEvent? preparedStart;
    private IReadOnlyList<string> configurationWarnings = [];

    // The supervisor restarts this service after a crash. This is not a new start of the daemon, so the field survives
    // the crash. It is true from the recorded start until the recorded stop.
    private bool isStartRecorded;

    /// <summary>
    /// The service records the last event while it stops, which can take as long as the timeout of
    /// <see cref="EventLog.RecordAsync"/>.
    /// </summary>
    public override TimeSpan StopLimit => TimeSpan.FromSeconds(10);

    /// <summary>
    /// Prepares the <c>daemon_started</c> event and adds a note if the previous daemon did not record its stop. This
    /// method must be called before other services record events. It has no effect if the start was already recorded.
    /// </summary>
    public Task PrepareStartAsync(string description, string configurationPath, IReadOnlyList<string> warnings)
    {
        return CallAsync(async () =>
        {
            if (isStartRecorded)
            {
                return true;
            }

            JsonObject? previousEvent = await WaitForStopOfPreviousDaemonAsync();
            configurationWarnings = warnings;

            preparedStart = new RecorderEvent(
                "daemon_started",
                description + DescribePreviousRun(previousEvent),
                new JsonObject
                {
                    ["configuration_path"] = configurationPath,
                    ["warnings"] = Json.ToArray(warnings),
                    ["previous_stop_was_recorded"] = IsStopRecorded(previousEvent),
                });

            return true;
        });
    }

    /// <summary>
    /// Records the prepared event and the warnings of the configuration. The method has no effect if the start was
    /// already recorded.
    /// </summary>
    public Task RecordStartAsync()
    {
        return CallAsync(async () =>
        {
            if (!isStartRecorded)
            {
                await eventLog.RecordAsync(preparedStart!);
                isStartRecorded = true;

                await eventLog.RecordAllAsync(configurationWarnings.Select(
                    warning => new RecorderEvent("configuration_warning", warning)));
            }

            return true;
        });
    }

    // The event log is not running if its crash caused this stop. The supervisor then restarts both services.
    protected override async Task TerminateAsync()
    {
        if (!isStartRecorded || !eventLog.IsRunning)
        {
            return;
        }

        // Without a request, the supervisor stops the daemon because of repeated crashes.
        (string description, string reason) = stopRequested.IsCancellationRequested
            ? ("The recorder stopped.", "stopped")
            : (
                "The recorder stopped because of repeated internal errors, whose details are in the recorder log.",
                "internal_error");

        await eventLog.RecordAsync(
            new RecorderEvent("daemon_stopped", description, new JsonObject { ["reason"] = reason }));

        isStartRecorded = false;
    }

    private async Task<JsonObject?> WaitForStopOfPreviousDaemonAsync()
    {
        JsonObject? latestEvent = EventLogFile.LatestEventIn(eventLogPath);

        for (int check = 0; check < StopCheckCount && !IsStopRecorded(latestEvent); check++)
        {
            await Task.Delay(StopCheckInterval);
            latestEvent = EventLogFile.LatestEventIn(eventLogPath);
        }

        return latestEvent;
    }

    // There is no previous event if the log is new.
    private static bool IsStopRecorded(JsonObject? previousEvent)
    {
        return previousEvent is null || Json.ReadString(previousEvent, "event_kind") == "daemon_stopped";
    }

    // Returns sentences with a leading space, or an empty string if the previous daemon recorded its stop.
    private static string DescribePreviousRun(JsonObject? previousEvent)
    {
        if (previousEvent is null || IsStopRecorded(previousEvent))
        {
            return "";
        }

        string latestEvent = Json.ReadWholeNumber(previousEvent, "occurred_at_unix_seconds") is { } occurredAt
            ? $" The latest event of that run is from {Clock.LocalTime(occurredAt)}."
            : "";

        return " The recorder could not record the end of its previous run, for example because of a power failure." +
            latestEvent;
    }
}
