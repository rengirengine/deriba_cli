using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Api;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Applies the configurations and the records of the worker.
///
/// The service passes a configuration to <see cref="StatusService"/> and <see cref="AlertService"/> at the start and
/// after a reload. If the new configuration is invalid, the daemon keeps the previous one. The service does not block
/// while the worker reloads the configuration, so a worker that does not respond cannot delay the stop of the daemon.
///
/// <see cref="RecordReader"/> delivers the records, and <see cref="MeasurementState"/> interprets them. This service
/// writes the resulting events to the event log and passes the results of the minutes to the alerts. All configurations
/// and records pass through this service, so that the other services receive them in the same order.
/// </summary>
internal sealed class Coordinator(
    string daemonSocketPath,
    EventLog eventLog,
    RunEvents runEvents,
    StatusService status,
    Worker worker,
    WorkerRequests workerRequests,
    AlertService alerts) : MailboxService
{
    // The worker records the targets and the network only when they change, and at the start of each hourly file. This
    // number of minutes always includes the start of a file.
    private const int EarlierMinutes = 70;

    // The worker can take 30 seconds to load the configuration. After that, the alerts can be busy with an evaluation.
    private static readonly TimeSpan ReloadTimeout = TimeSpan.FromSeconds(60);

    // The interval between checks of the socket while the first worker loads the configuration.
    private static readonly TimeSpan SocketCheckInterval = TimeSpan.FromMilliseconds(200);

    // The worker normally responds immediately. After this timeout, the daemon continues without the earlier records.
    private static readonly TimeSpan EarlierRecordsTimeout = TimeSpan.FromSeconds(5);

    // The targets of the applied configuration, for comparison during a reload.
    private IReadOnlyList<string> targetIdentifiers = [];
    private bool isStartRecorded;

    // Receives the result of the current reload, or null while none is running.
    private TaskCompletionSource<ReloadSummary>? reload;

    /// <summary>
    /// Reloads the configuration file through the worker. Throws a <see cref="RequestRefusedException"/> if this fails
    /// or if another reload is running.
    /// </summary>
    public Task<ReloadSummary> ReloadAsync()
    {
        return CallAsync<ReloadSummary>(answer =>
        {
            if (reload is null)
            {
                reload = answer;
                _ = LoadAsync(answer);
            }
            else
            {
                answer.SetException(new RequestRefusedException(
                    StatusCodes.Status503ServiceUnavailable,
                    "the recorder is already loading the configuration. Try again in a few seconds"));
            }

            return Task.CompletedTask;
        }).WaitAsync(ReloadTimeout);
    }

    /// <summary>
    /// Records the start of the daemon. The API calls this method after it has opened the socket.
    /// </summary>
    public Task RecordStartAsync()
    {
        return CallAsync(async () =>
        {
            await runEvents.RecordStartAsync();
            isStartRecorded = true;
            return true;
        });
    }

    /// <summary>
    /// Applies the next records of the worker. The task completes after their events have been recorded and the alerts
    /// have been evaluated. The result is false before the start of the daemon is recorded and during a reload. The
    /// caller must then request the same records again.
    /// </summary>
    public async Task<bool> HandleRecordsAsync(NextRecords nextRecords)
    {
        Task? evaluation = await CallAsync<Task?>(async () =>
        {
            // The start of the daemon must precede the events of the records in the log. During a reload, the records
            // can already belong to the new configuration. This service does not store them until the reload ends,
            // because they would be lost if it crashed.
            if (!isStartRecorded || reload is not null)
            {
                return null;
            }

            // The alerts receive the minutes in the order of the records, but this service does not wait for the
            // evaluation.
            return alerts.HandleMinutesAsync(await ApplyRecordsAsync(nextRecords));
        });

        if (evaluation is null)
        {
            return false;
        }

        try
        {
            await evaluation;
        }
        catch (ServiceNotRunningException)
        {
            // The alerts are restarted after a crash. The records have already been applied, and their events would be
            // recorded twice if the caller requested them again.
        }

        return true;
    }

    protected override async Task InitializeAsync(CancellationToken cancellationToken)
    {
        reload = null;
        isStartRecorded = false;
        LoadedConfiguration configuration = await WaitForConfigurationAsync(cancellationToken);
        await PrepareStartAsync(configuration);
        await ApplyConfigurationAsync(configuration);
    }

    // If two daemons start simultaneously, both can check the socket before either of them opens it. The worker of the
    // second daemon then waits for the lock of the data directory, and the second daemon would start to measure when
    // the user stops the first one. Therefore, this method checks the socket until the worker has loaded the
    // configuration.
    private async Task<LoadedConfiguration> WaitForConfigurationAsync(CancellationToken cancellationToken)
    {
        while (true)
        {
            LoadedConfiguration? configuration = null;
            string? problem = null;

            try
            {
                configuration = await worker.WaitForConfigurationAsync(SocketCheckInterval, cancellationToken);
            }
            catch (WorkerException error)
            {
                problem = error.Message;
            }
            catch (TimeoutException)
            {
                // The worker is still loading the configuration.
            }

            await DaemonSocket.RefuseIfInUseAsync(daemonSocketPath);

            if (problem is not null)
            {
                throw new StartRefusedException(problem);
            }

            if (configuration is not null)
            {
                return configuration;
            }
        }
    }

    private Task PrepareStartAsync(LoadedConfiguration configuration)
    {
        WorkerDescription description = worker.Description!;

        return runEvents.PrepareStartAsync(
            $"The recorder started as the process {Environment.ProcessId} with the configuration file " +
            $"{Text.DescribePath(configuration.ConfigurationPath)} and measures " +
            $"{DescribeTargetsAndProbes(configuration.Targets.Count, ProbeCount(configuration))}. " +
            $"The programs of the recorder are deribad {StatusService.DaemonVersion} and deriba " +
            $"{description.WorkerVersion} for {Text.DescribeOperatingSystem(description.OperatingSystem)} on " +
            $"{description.Architecture}.",
            configuration.ConfigurationPath,
            configuration.Warnings);
    }

    private async Task ApplyConfigurationAsync(LoadedConfiguration configuration)
    {
        await alerts.ConfigureAsync(configuration);
        await status.ConfigureAsync(configuration.Targets);
        targetIdentifiers = [.. configuration.Targets.Select(target => target.TargetIdentifier)];
    }

    // Returns the minutes for the evaluation of the alerts.
    private async Task<IReadOnlyList<MinuteRecord>> ApplyRecordsAsync(NextRecords nextRecords)
    {
        // This requires a later record. Without one, the request for the earlier records would block until the next
        // record is available.
        if (nextRecords.LastRecordNumber is { } laterNumber)
        {
            await ReadEarlierRecordsAsync(laterNumber);
        }

        List<MinuteRecord> minutes = [];

        foreach (WorkerRecord record in nextRecords.UsedRecords)
        {
            MeasurementState.Change change = await status.ApplyAsync(record);
            await eventLog.RecordAllAsync(change.Events);

            if (change.MinuteForAlerts is not null)
            {
                minutes.Add(change.MinuteForAlerts);
            }
        }

        if (await status.PutProblemAsync(nextRecords.Problem) is { } problemEvent)
        {
            await eventLog.RecordAsync(problemEvent);
        }

        return minutes;
    }

    // The status is empty after the start of the daemon and after a crash of the status service. The earlier records
    // then provide the targets and the network. They are needed for two reasons. The current minute can contain pings
    // of the previous worker, possibly to another host. Furthermore, the worker does not record the network again while
    // it is unchanged.
    //
    // The events of the earlier records are not recorded again.
    private async Task ReadEarlierRecordsAsync(long laterNumber)
    {
        if (await status.EmptySinceAsync() is not { } emptySince)
        {
            return;
        }

        long since = emptySince - (EarlierMinutes * 60);
        long? lastNumber = null;

        // Record numbers are usually Unix times in milliseconds. However, they can be ahead of the clock if the clock
        // was changed, so they do not show which records are earlier than the start.
        while (lastNumber is null || lastNumber < laterNumber)
        {
            NextRecords earlierRecords;

            try
            {
                earlierRecords = lastNumber is null
                    ? await workerRequests.RecordsSinceAsync(since, EarlierRecordsTimeout)
                    : await workerRequests.NextRecordsAsync(lastNumber, EarlierRecordsTimeout);
            }
            catch (WorkerException)
            {
                return;
            }

            // The worker returns the records of one hourly file at a time. If the user has deleted the record with the
            // last number in the meantime, it returns the records of the oldest file.
            if (earlierRecords.LastRecordNumber is not { } nextNumber || nextNumber <= lastNumber)
            {
                return;
            }

            foreach (WorkerRecord record in earlierRecords.UsedRecords)
            {
                double? unixSeconds = (record as TargetsRecord)?.UnixSeconds ?? (record as NetworkRecord)?.UnixSeconds;

                // The first file can contain records from before the requested time.
                if (unixSeconds >= since && unixSeconds < emptySince)
                {
                    await status.ApplyAsync(record);
                }
            }

            lastNumber = nextNumber;
        }
    }

    private async Task LoadAsync(TaskCompletionSource<ReloadSummary> answer)
    {
        Task<LoadedConfiguration> loading = worker.ReloadAsync();
        await Task.WhenAny(loading);
        Send(() => FinishReloadAsync(answer, loading));
    }

    private async Task FinishReloadAsync(
        TaskCompletionSource<ReloadSummary> answer, Task<LoadedConfiguration> loading)
    {
        // This service was restarted during the reload and has already applied the new configuration.
        if (reload != answer)
        {
            return;
        }

        try
        {
            LoadedConfiguration configuration = await loading;
            IReadOnlyList<string> previousIdentifiers = targetIdentifiers;
            await ApplyConfigurationAsync(configuration);
            ReloadSummary summary = Summarize(configuration, previousIdentifiers);
            await RecordReloadAsync(summary);
            answer.SetResult(summary);
        }
        catch (WorkerException error)
        {
            await eventLog.RecordAsync(new RecorderEvent(
                "configuration_reload_failed",
                "The recorder could not load the changed configuration and continues to use the previous one: " +
                $"{error.Message}."));

            answer.SetException(new RequestRefusedException(
                StatusCodes.Status422UnprocessableEntity, DescribeRefusal(error)));
        }

        reload = null;
    }

    private static string DescribeRefusal(WorkerException error)
    {
        bool isCausedByWorker = error.Kind
            is WorkerException.Unavailable or WorkerException.DidNotAnswer or WorkerException.MalformedResult;

        return isCausedByWorker
            ? $"{error.Message}. The recorder continues to use the previous configuration. " +
              "Restart the recorder with `deriba stop` and `deriba start` to load the changed file"
            : $"{error.Message}. The recorder continues to use the previous configuration";
    }

    private ReloadSummary Summarize(LoadedConfiguration configuration, IReadOnlyList<string> previousIdentifiers)
    {
        return new ReloadSummary
        {
            Reloaded = true,
            ConfigurationPath = configuration.ConfigurationPath,
            MeasuredTargetCount = configuration.Targets.Count,
            ProbeCount = ProbeCount(configuration),
            Warnings = configuration.Warnings,
            AddedTargetIdentifiers =
                [.. targetIdentifiers.Except(previousIdentifiers).Order(StringComparer.Ordinal)],
            RemovedTargetIdentifiers =
                [.. previousIdentifiers.Except(targetIdentifiers).Order(StringComparer.Ordinal)],
        };
    }

    private async Task RecordReloadAsync(ReloadSummary summary)
    {
        string description =
            $"The recorder loaded the configuration file {Text.DescribePath(summary.ConfigurationPath)} and now " +
            $"measures {DescribeTargetsAndProbes(summary.MeasuredTargetCount, summary.ProbeCount)}." +
            DescribeAddedTargets(summary.AddedTargetIdentifiers) +
            DescribeRemovedTargets(summary.RemovedTargetIdentifiers);

        JsonObject details = JsonSerializer.SerializeToNode(summary, Json.Types.ReloadSummary)!.AsObject();
        await eventLog.RecordAsync(new RecorderEvent("configuration_reloaded", description, details));

        await eventLog.RecordAllAsync(
            summary.Warnings.Select(warning => new RecorderEvent("configuration_warning", warning)));
    }

    // Returns a sentence with a leading space, or an empty string.
    private static string DescribeAddedTargets(IReadOnlyList<string> identifiers)
    {
        return identifiers.Count switch
        {
            0 => "",
            1 => $" The new target is {identifiers[0]}.",
            _ => $" The new targets are {Text.JoinWithAnd(identifiers)}.",
        };
    }

    private static string DescribeRemovedTargets(IReadOnlyList<string> identifiers)
    {
        return identifiers.Count switch
        {
            0 => "",
            1 => $" The configuration no longer contains the target {identifiers[0]}.",
            _ => $" The configuration no longer contains the targets {Text.JoinWithAnd(identifiers)}.",
        };
    }

    // Returns the number of probes that measure at least one target.
    private static int ProbeCount(LoadedConfiguration configuration)
    {
        return configuration.Targets.Select(target => target.ProbeName).Distinct().Count();
    }

    // Returns a phrase such as "3 targets with 1 probe".
    private static string DescribeTargetsAndProbes(int targetCount, int probeCount)
    {
        return $"{Text.DescribeCount(targetCount, "target", "targets")} with " +
            Text.DescribeCount(probeCount, "probe", "probes");
    }
}
