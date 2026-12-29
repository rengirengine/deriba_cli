using System.Reflection;
using Deribad.Alerts;
using Deribad.Api;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Stores the measurements of the daemon and creates the document of GET /v1/status.
///
/// The service starts before most others, so the ping counters and the latest minutes are kept when the supervisor
/// restarts one of them after a crash. A crash of this service clears the measurements, because they may have caused
/// it.
/// </summary>
internal sealed class StatusService(string configurationPath, string? metricsAddress) : MailboxService
{
    // The status reports this time as the start of the daemon. A restart of the service does not change it.
    private readonly long daemonStartedAtUnixSeconds = Clock.NowUnixSeconds;

    private long serviceStartedAtUnixSeconds;
    private MeasurementState measurements = new();

    /// <summary>
    /// The version of the daemon, which make sets. The worker reports its version separately. After an upgrade, the
    /// daemon reports the old version until it is restarted.
    /// </summary>
    public static string DaemonVersion { get; } =
        typeof(StatusService).Assembly
            .GetCustomAttribute<AssemblyInformationalVersionAttribute>()!.InformationalVersion;

    /// <summary>
    /// Sets the targets of a loaded configuration (see <see cref="MeasurementState.Configure"/>).
    /// </summary>
    public Task ConfigureAsync(IReadOnlyList<Target> targets)
    {
        return CallAsync(() =>
        {
            measurements = measurements.Configure(targets);
            return Task.FromResult(true);
        });
    }

    /// <summary>
    /// Returns the start time of the service while no record has contained the measured targets. Returns null
    /// afterwards.
    /// </summary>
    public Task<long?> EmptySinceAsync()
    {
        return CallAsync(() => Task.FromResult<long?>(
            measurements.Recording.IsEmpty ? serviceStartedAtUnixSeconds : null));
    }

    /// <summary>
    /// Applies a record. Returns its events and the minute for the evaluation of the alerts.
    /// </summary>
    public Task<MeasurementState.Change> ApplyAsync(WorkerRecord record)
    {
        return CallAsync(() =>
        {
            MeasurementState.Change change = measurements.Apply(record);
            measurements = change.State;
            return Task.FromResult(change);
        });
    }

    /// <summary>Stores a problem of the worker and returns its event.</summary>
    public Task<RecorderEvent?> PutProblemAsync(string? problem)
    {
        return CallAsync(() =>
        {
            (measurements, RecorderEvent? problemEvent) = measurements.PutProblem(problem);
            return Task.FromResult(problemEvent);
        });
    }

    /// <summary>Returns the measurements for GET /metrics.</summary>
    public Task<MeasurementState> MeasurementsAsync()
    {
        return CallAsync(() => Task.FromResult(measurements));
    }

    /// <summary>
    /// Returns the document of GET /v1/status. <paramref name="workerProblem"/> is the reason why the daemon is not
    /// currently measuring, or null.
    /// </summary>
    public async Task<StatusDocument> DocumentAsync(
        IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>> activeAlerts,
        string workerVersion,
        string? workerProblem,
        bool isServingMetrics)
    {
        MeasurementState state = await MeasurementsAsync();
        Connection connection = state.Connection;

        return new StatusDocument
        {
            DaemonProcessId = Environment.ProcessId,
            DaemonVersion = DaemonVersion,
            WorkerVersion = workerVersion,
            WorkerProblem = workerProblem,
            StartedAtUnixSeconds = daemonStartedAtUnixSeconds,
            ConfigurationPath = configurationPath,
            MetricsAddress = metricsAddress,
            IsServingMetrics = isServingMetrics,
            MeasuredTargetCount = state.TargetStatuses.Count,
            MeasuredUntilUnixSeconds = state.MeasuredUntilUnixSeconds,
            Targets =
            [
                .. state.TargetStatuses.Select(status => new TargetDocument
                {
                    TargetIdentifier = status.Target.TargetIdentifier,
                    Host = status.Target.Host,
                    ProbeName = status.Target.ProbeName,
                    ProbeType = status.Target.ProbeType,
                    IntervalSeconds = status.Target.IntervalSeconds,
                    RouteIntervalSeconds = status.Target.RouteIntervalSeconds,
                    LastMinute = status.LastMinute,
                    ActiveAlerts = activeAlerts.GetValueOrDefault(status.Target.TargetIdentifier) ?? [],
                }),
            ],
            LastWake = state.LastWake,
            Network = connection.Network is null
                ? null
                : new NetworkDocument(connection.Network.Description, connection.NetworkSinceUnixSeconds!.Value),
            Link = connection.LatestMinute?.Link is { } link
                ? new ObservedLink(link, connection.LatestMinute.EndUnixSeconds)
                : null,
        };
    }

    protected override Task InitializeAsync(CancellationToken cancellationToken)
    {
        serviceStartedAtUnixSeconds = Clock.NowUnixSeconds;
        measurements = new MeasurementState();
        return Task.CompletedTask;
    }
}
