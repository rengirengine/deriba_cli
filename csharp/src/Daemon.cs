using Deribad.Alerts;
using Deribad.Api;
using Deribad.Events;
using Deribad.Protocol;
using Deribad.Services;

namespace Deribad;

/// <summary>
/// The complete daemon: its services, and the order in which the <see cref="Supervisor"/> starts them. The order has
/// these reasons:
/// <list type="bullet">
/// <item>The <see cref="RecordReader"/> starts before the worker, so that it continues after its last record when the
/// supervisor restarts the worker service.</item>
/// <item>The <see cref="Coordinator"/> waits until the worker has loaded the configuration. The API starts after it, so
/// <c>deriba start</c> receives its first response only when the daemon is measuring.</item>
/// <item>The TCP address for GET /metrics is opened before the Unix socket, so that Prometheus can scrape the metrics
/// when <c>deriba start</c> returns.</item>
/// <item>The rotation of the daemon log and the repairs start last, because no other service depends on them.</item>
/// </list>
/// </summary>
internal sealed class Daemon : IDisposable
{
    private readonly DaemonSettings settings;
    private readonly CancellationTokenSource stopRequest = new();
    private readonly Notifier notifier;
    private readonly Worker worker;
    private readonly Supervisor supervisor;

    public Daemon(DaemonSettings settings, ILogger logger)
    {
        this.settings = settings;
        notifier = new Notifier(settings.StateDirectory, settings.NotifierProgram);

        var eventLog = new EventLog(new EventLogFile(settings.EventLogPath, logger), logger);
        var runEvents = new RunEvents(eventLog, settings.EventLogPath, stopRequest.Token);
        var status = new StatusService(settings.ConfigurationPath, settings.MetricsAddress);
        var deliveries = new DeliveryService(notifier.DeliverAsync, eventLog.RecordAsync, logger);

        var loadArguments = new LoadArguments
        {
            ConfigurationPath = settings.ConfigurationPath,
            DefaultDataDirectory = settings.DefaultDataDirectory,
        };

        worker = new Worker(settings.WorkerProgram, loadArguments, eventLog.RecordAsync, logger);
        var workerRequests = new WorkerRequests(worker);

        var alerts = new AlertService(
            settings.StateDirectory,
            workerRequests.EvaluateAlertsAsync,
            workerRequests.PlaceOfProblemAsync,
            deliveries,
            eventLog.RecordAsync);

        var coordinator = new Coordinator(
            settings.DaemonSocketPath, eventLog, runEvents, status, worker, workerRequests, alerts);

        var recordReader = new RecordReader(
            after => workerRequests.NextRecordsAsync(after), coordinator.HandleRecordsAsync, worker.Replace, logger);

        MetricsApi? metricsApi = null;

        var endpoints = new ApiEndpoints(
            eventLog,
            status,
            worker,
            alerts,
            coordinator,
            isServingMetrics: () => metricsApi is { IsListening: true },
            RequestStop);

        List<Service> services =
            [eventLog, runEvents, status, recordReader, deliveries, worker, alerts, coordinator];

        if (settings.MetricsAddress is not null)
        {
            metricsApi = new MetricsApi(settings.MetricsAddress, endpoints.Metrics, logger);
            services.Add(metricsApi);
        }

        services.Add(new LocalApi(settings.DaemonSocketPath, endpoints.All, coordinator.RecordStartAsync, logger));

        // Without a log file, the output goes to a terminal or to journald, which the daemon does not rotate.
        if (settings.DaemonLogPath is not null)
        {
            services.Add(new DaemonLogRotation(settings.DaemonLogPath, logger));
        }

        if (settings.MakesRepairs)
        {
            services.Add(new Repairs(settings.WorkerProgram, logger));
        }

        Services = services;
        supervisor = new Supervisor(services, logger);
    }

    /// <summary>The services in the order of their start.</summary>
    public IReadOnlyList<Service> Services { get; }

    /// <summary>Stops the daemon, also during its start.</summary>
    public void RequestStop()
    {
        stopRequest.Cancel();
    }

    /// <summary>
    /// Starts the daemon. Throws an exception if this fails (see <see cref="Supervisor.StartAsync"/>).
    /// </summary>
    public async Task StartAsync()
    {
        // This check runs before the services start. Otherwise, a second daemon would start a worker and write to the
        // event log of the first daemon before its API detects that the socket is in use.
        await DaemonSocket.RefuseIfInUseAsync(settings.DaemonSocketPath);
        notifier.RemoveOldMessages();
        await supervisor.StartAsync(stopRequest.Token);
    }

    /// <summary>
    /// Runs until <see cref="RequestStop"/> is called, and then stops the services. Returns false if the daemon stops
    /// because its services crash repeatedly.
    /// </summary>
    public async Task<bool> RunAsync()
    {
        bool isStopRequested = await supervisor.RunAsync(stopRequest.Token);
        worker.PrepareToStop();
        await supervisor.StopAsync();
        return isStopRequested;
    }

    public void Dispose()
    {
        stopRequest.Dispose();
    }
}
