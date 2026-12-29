using System.Net.Sockets;
using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Alerts;
using Deribad.Api;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Programs;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;
using static Deribad.Tests.Support.TestData;
using Stopwatch = System.Diagnostics.Stopwatch;

namespace Deribad.Tests.Services;

/// <summary>
/// Runs <see cref="Coordinator"/> with the other services of <see cref="Daemon"/> and the invented worker. The tests
/// replace <see cref="RecordReader"/> and pass the records themselves.
/// </summary>
[TestClass]
public sealed class CoordinatorTests : DirectoryTest
{
    private const string UnknownProbe = "line 1: unknown probe";

    private readonly TestLog log = new();
    private readonly Stack<Service> startedServices = [];

    // A test replaces the completed task to delay the evaluation of the alerts.
    private readonly TaskCompletionSource evaluationStarted = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private Task evaluationMayEnd = Task.CompletedTask;

    private string EventLogPath => PathOf("events.jsonl");

    private string SocketPath => PathOf("deribad.sock");

    // An answer of the worker can wait until this file exists.
    private string ReleasePath => PathOf("release");

    // The worker has no earlier records unless the test defines them.
    private InventedWorker Program =>
        field ??= new InventedWorker(TestDirectory).Answers("sampling.next", Records());

    private EventLog EventLog => field ??= new EventLog(new EventLogFile(EventLogPath, log), log);

    private RunEvents RunEvents => field ??= new RunEvents(EventLog, EventLogPath, CancellationToken.None);

    private StatusService Status => field ??= new StatusService("/test/config", metricsAddress: null);

    private DeliveryService Deliveries =>
        field ??= new DeliveryService((_, _, _) => Task.FromResult<string?>(null), EventLog.RecordAsync, log);

    private Worker Worker => field ??= new Worker(
        Program.Write(),
        new LoadArguments { ConfigurationPath = "/test/config", DefaultDataDirectory = TestDirectory },
        EventLog.RecordAsync,
        log);

    private AlertService Alerts => field ??= new AlertService(
        TestDirectory, EvaluateAsync, () => Task.FromResult<string?>(null), Deliveries, EventLog.RecordAsync);

    private Coordinator Coordinator => field ??= new Coordinator(
        SocketPath, EventLog, RunEvents, Status, Worker, new WorkerRequests(Worker), Alerts);

    private ApiEndpoints Endpoints => field ??= new ApiEndpoints(
        EventLog, Status, Worker, Alerts, Coordinator, isServingMetrics: () => false, requestStop: () => { });

    [TestCleanup]
    public async Task StopServices()
    {
        while (startedServices.TryPop(out Service? service))
        {
            await service.StopAsync();
        }
    }

    [TestMethod]
    public async Task A_start_describes_the_configuration_in_an_event()
    {
        const string Warning = "line 3: step does not have an effect";
        LoadedConfiguration configuration = Configuration([Target("A"), Target("B") with { ProbeName = "Web" }]);
        await StartAsync(configuration with { Warnings = [Warning] });

        IReadOnlyList<JsonNode> events = ReadEvents();
        Assert.AreSequenceEqual(["daemon_started", "configuration_warning"], EventKinds());
        Assert.AreEqual(Warning, DescriptionOf(events[1]));

        Assert.AreEqual(
            $"The recorder started as the process {Environment.ProcessId} with the configuration file /test/config " +
            "and measures 2 targets with 2 probes. The programs of the recorder are deribad " +
            $"{StatusService.DaemonVersion} and deriba test for test on test.",
            DescriptionOf(events[0]));

        Assert.IsTrue(events[0]["previous_stop_was_recorded"]!.GetValue<bool>());
        Assert.AreEqual($"""["{Warning}"]""", events[0]["warnings"]!.ToJsonString());
        Assert.HasCount(2, (await Status.MeasurementsAsync()).TargetStatuses);

        // This corresponds to a restart by the supervisor after a crash, during which the daemon itself continues to
        // run.
        await Coordinator.StopAsync();
        await Coordinator.StartAsync(CancellationToken.None);
        await Coordinator.RecordStartAsync();
        Assert.AreSequenceEqual(["daemon_started", "configuration_warning"], EventKinds());
    }

    [TestMethod]
    public async Task Records_are_not_requested_again_if_the_alerts_are_not_running()
    {
        await StartAsync(Configuration([Target("A")]));
        await Alerts.StopAsync();
        long now = Clock.NowUnixSeconds;

        Assert.IsTrue(await Coordinator.HandleRecordsAsync(NextRecords(
            NetworkRecord(now - 5, Network("IPv4 through en0")), NetworkRecord(now, Network("IPv4 through en7")))));

        Assert.AreSequenceEqual(["daemon_started", "network_changed"], EventKinds());
    }

    // The worker is already measuring while the daemon waits for the last event of the previous daemon.
    [TestMethod]
    public async Task Records_before_the_recorded_start_stay_with_the_worker()
    {
        await StartOtherServicesAsync();
        await StartCoordinatorAsync();
        long now = Clock.NowUnixSeconds;

        NextRecords records = NextRecords(
            NetworkRecord(now - 5, Network("IPv4 through en0")), NetworkRecord(now, Network("IPv4 through en7")));

        Assert.IsFalse(await Coordinator.HandleRecordsAsync(records));
        Assert.IsFalse(File.Exists(EventLogPath));

        await Coordinator.RecordStartAsync();
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(records));
        Assert.AreSequenceEqual(["daemon_started", "network_changed"], EventKinds());
    }

    [TestMethod]
    public async Task A_recorder_does_not_start_if_its_first_worker_fails()
    {
        Program.Answers("configuration.load", InventedWorker.Refusal(UnknownProbe));
        await StartOtherServicesAsync();

        StartRefusedException refusal =
            await Assert.ThrowsExactlyAsync<StartRefusedException>(StartCoordinatorAsync);

        Assert.AreEqual(UnknownProbe, refusal.Message);
        await StopServices();
        Assert.IsFalse(File.Exists(EventLogPath));
    }

    // `deriba start` prints the output of the daemon.
    [TestMethod]
    public async Task The_daemon_prints_why_it_does_not_start()
    {
        string daemon = Path.Combine(AppContext.BaseDirectory, "deribad");

        var environment = new Dictionary<string, string>
        {
            ["DERIBA_CONFIG"] = "/test/config",
            ["DERIBA_DEFAULT_DATA_DIRECTORY"] = TestDirectory,
            ["DERIBA_DAEMON_SOCKET"] = SocketPath,
            ["DERIBA_EVENT_LOG"] = EventLogPath,
            ["DERIBA_STATE_DIRECTORY"] = TestDirectory,
            ["DERIBA_WORKER_PROGRAM"] =
                Program.Answers("configuration.load", InventedWorker.Refusal(UnknownProbe)).Write(),
        };

        // The first line belongs to the recorder log, and `deriba start` prints the second one.
        Assert.MatchesRegex(
            $@"^the program \S+ ended with the exit status 1 and printed ""\S+ \S+ \[error\] " +
            $@"The recorder could not start: {UnknownProbe}\. deribad: {UnknownProbe}""$",
            await ExternalProgram.RunAsync(daemon, ["start"], "/dev/null", Waiting.Limit, environment));

        Assert.IsFalse(File.Exists(EventLogPath));
    }

    // Both daemons have checked the socket before either of them opened it. The worker of the second daemon either
    // waits for the lock of the data directory or uses a different data directory and has loaded its configuration.
    [TestMethod]
    [DataRow(false)]
    [DataRow(true)]
    public async Task The_second_of_two_recorders_that_start_together_ends_without_a_trace(bool hasLoadedConfiguration)
    {
        using var firstRecorder = new Socket(AddressFamily.Unix, SocketType.Stream, ProtocolType.Unspecified);
        firstRecorder.Bind(new UnixDomainSocketEndPoint(SocketPath));
        firstRecorder.Listen();

        Program.Answers(
            "configuration.load",
            hasLoadedConfiguration ? Loaded(Configuration([Target("A")])) : InventedWorker.Silence);

        await StartOtherServicesAsync();

        StartRefusedException refusal =
            await Assert.ThrowsExactlyAsync<StartRefusedException>(StartCoordinatorAsync);

        Assert.AreEqual(
            $"another recorder is already running and uses the socket {SocketPath}. Stop it with `deriba stop`",
            refusal.Message);

        await StopServices();
        Assert.IsFalse(File.Exists(EventLogPath));
    }

    [TestMethod]
    public async Task The_records_become_the_status_and_the_alerts_and_the_events()
    {
        Target target = Target("A") with { AlertNames = ["down"] };
        await StartAsync(Configuration([target], Alert("down")));
        long endedAt = Clock.StartOfMinute(Clock.NowUnixSeconds);
        long changedAt = endedAt - 50;

        NextRecords records = NextRecords(
            TargetsRecord(endedAt - 120, target),
            NetworkRecord(endedAt - 120, Network("IPv4 through en0")),
            MinuteAt(endedAt - 120, TargetMinute("A", 0)),
            NetworkRecord(changedAt + 0.5, Network("IPv4 through en7")),
            MinuteAt(endedAt - 60, TargetMinute("A", 100)));

        Assert.IsTrue(await Coordinator.HandleRecordsAsync(records));

        IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>> activeAlerts = await Alerts.ActiveAlertsAsync();
        Assert.AreSequenceEqual(["A"], activeAlerts.Keys);
        Assert.AreSequenceEqual([new ActiveAlert("down", endedAt)], activeAlerts["A"]);
        Assert.AreEqual(endedAt, (await Status.MeasurementsAsync()).MeasuredUntilUnixSeconds);

        IReadOnlyList<JsonNode> events = ReadEvents();
        Assert.AreSequenceEqual(["daemon_started", "network_changed", "alert_raised"], EventKinds());
        Assert.AreEqual(changedAt, events[1]["occurred_at_unix_seconds"]!.GetValue<long>());
        Assert.AreEqual(endedAt, events[2]["occurred_at_unix_seconds"]!.GetValue<long>());

        // The worker repeats the problem in each response until it is solved.
        NextRecords problem = NextRecords() with { Problem = "writing the ping log: no space left on device" };
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(problem));
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(problem));
        Assert.AreSequenceEqual(["storage_failed"], EventKinds().Skip(3));
    }

    // The daemon requests further records only after it has handled the current ones. This limits the memory use if the
    // records cover many days.
    [TestMethod]
    public async Task The_next_request_for_records_waits_for_the_evaluation_of_the_alerts_but_the_coordinator_does_not()
    {
        var evaluationEnd = new TaskCompletionSource();
        evaluationMayEnd = evaluationEnd.Task;
        Task<bool> handling = await StartWithEvaluationAsync();

        // The coordinator responds to this call although the evaluation is still running.
        await Coordinator.RecordStartAsync();
        Assert.IsFalse(handling.IsCompleted);

        evaluationEnd.SetResult();
        Assert.IsTrue(await handling);
    }

    // The worker writes the network again only in the first record of the next file. The previous worker wrote two
    // files in the last 70 minutes.
    [TestMethod]
    public async Task A_new_recorder_knows_the_previous_network()
    {
        long now = Clock.NowUnixSeconds;

        // The new worker may already have recorded the current network. The time is far enough in the future that it is
        // after the start of the services, also on a slow computer.
        NetworkRecord changed = NetworkRecord(now + 30.5, Network("IPv4 through en7"));

        Program.Answers(
            "sampling.next",
            Records(UnusedRecord(now - 4_100), UnusedRecord(now - 3_700)),
            Records(FileStarted(now - 600.5, Network("IPv4 through en0")), changed));

        await StartAsync(Configuration([]));
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(NextRecords(changed)));

        Assert.AreSequenceEqual(["daemon_started", "network_changed"], EventKinds());
        Assert.AreEqual("IPv4 through en0", ReadEvents()[1]["previous_network"]!.GetValue<string>());

        JsonNode[] arguments =
        [
            .. Program.ReceivedRequests()
                .Where(request => request["operation"]!.GetValue<string>() == "sampling.next")
                .Select(request => request["arguments"]!),
        ];

        Assert.HasCount(2, arguments);
        Assert.IsNull(arguments[0]["after"]);
        Assert.IsInRange(now - 4_200, now - 4_100, arguments[0]["since_unix_seconds"]!.GetValue<long>());
        Assert.AreEqual($$"""{"after":{{(now - 3_700) * 1000}}}""", arguments[1].ToJsonString());
    }

    // The numbers of the records always increase. After the clock was changed, they are therefore ahead of it.
    [TestMethod]
    public async Task A_new_recorder_knows_the_previous_network_after_a_change_of_the_clock()
    {
        const long ahead = 7_200_000;
        long now = Clock.NowUnixSeconds;
        NetworkRecord changed = NetworkRecord(now + 30.5, Network("IPv4 through en7"));
        changed = changed with { RecordNumber = changed.RecordNumber + ahead };
        FileStartedRecord started = FileStarted(now - 600.5, Network("IPv4 through en0"));
        started = started with { RecordNumber = started.RecordNumber + ahead };
        WorkerRecord earlier = UnusedRecord(now - 3_700);
        earlier = earlier with { RecordNumber = earlier.RecordNumber + ahead };

        Program.Answers("sampling.next", Records(earlier), Records(started, changed));
        await StartAsync(Configuration([]));
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(NextRecords(changed)));

        Assert.AreSequenceEqual(["daemon_started", "network_changed"], EventKinds());
        Assert.HasCount(2, Program.ReceivedOperations().Where(operation => operation == "sampling.next"));
    }

    // The minute of the start contains pings of both workers.
    [TestMethod]
    public async Task A_new_recorder_knows_the_previous_targets()
    {
        long now = Clock.NowUnixSeconds;
        Target[] targets = [Target("Kept"), Target("Moved"), Target("New")];

        Program.Answers(
            "sampling.next",
            Records(TargetsRecord(now - 600.5, Target("Kept"), Target("Moved") with { Host = "old.example" })));

        await StartAsync(Configuration(targets));

        NextRecords records = NextRecords(
            TargetsRecord(now + 0.5, targets),
            MinuteAt(
                Clock.StartOfMinute(now), TargetMinute("Kept", 0), TargetMinute("Moved", 70), TargetMinute("New", 0)));

        Assert.IsTrue(await Coordinator.HandleRecordsAsync(records));
        IReadOnlyList<TargetStatus> statuses = (await Status.MeasurementsAsync()).TargetStatuses;
        Assert.AreSequenceEqual([true, false, true], statuses.Select(status => status.LastMinute is not null));
    }

    [TestMethod]
    public async Task A_new_recorder_knows_nothing_about_a_worker_that_ended_long_ago()
    {
        long now = Clock.NowUnixSeconds;

        // If all files are older than the requested time, the worker returns the records of the newest one.
        Program.Answers("sampling.next", Records(FileStarted(now - 5_000, Network("IPv4 through en0"))));
        await StartAsync(Configuration([]));
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(NextRecords(TargetsRecord(now + 0.5))));
        Assert.Contains("sampling.next", Program.ReceivedOperations());
        Assert.IsNull((await Status.MeasurementsAsync()).Connection.Network);
    }

    [TestMethod]
    public async Task A_reload_describes_what_it_changed()
    {
        await StartAsync(
            Configuration([Target("A"), Target("B")]), Loaded(Configuration([Target("B"), Target("C")])));

        ReloadSummary summary = await Coordinator.ReloadAsync();

        Assert.AreEqual(
            """{"reloaded":true,"configuration_path":"/test/config","measured_target_count":2,"probe_count":1""" +
            ""","warnings":[],"added_target_identifiers":["C"],"removed_target_identifiers":["A"]}""",
            JsonSerializer.Serialize(summary, Json.Types.ReloadSummary));

        JsonNode reloaded = ReadEvents()[^1];
        Assert.AreEqual("configuration_reloaded", KindOf(reloaded));
        Assert.AreEqual(1, reloaded["probe_count"]!.GetValue<int>());

        Assert.AreEqual(
            "The recorder loaded the configuration file /test/config and now measures 2 targets with 1 probe. " +
            "The new target is C. The configuration no longer contains the target A.",
            DescriptionOf(reloaded));

        Assert.AreSequenceEqual(["B", "C"], await MeasuredTargetsAsync());
    }

    [TestMethod]
    public async Task A_reload_of_an_invalid_configuration_keeps_the_previous_one()
    {
        await StartAsync(
            Configuration([Target("A")]), InventedWorker.Refusal(UnknownProbe), InventedWorker.Exit(3));

        RequestRefusedException refusal =
            await Assert.ThrowsExactlyAsync<RequestRefusedException>(Coordinator.ReloadAsync);

        Assert.AreEqual(422, refusal.Status);
        Assert.AreEqual(
            $"{UnknownProbe}. The recorder continues to use the previous configuration", refusal.Message);

        JsonNode failed = ReadEvents()[^1];
        Assert.AreEqual("configuration_reload_failed", KindOf(failed));

        Assert.AreEqual(
            "The recorder could not load the changed configuration and continues to use the previous one: " +
            $"{UnknownProbe}.",
            DescriptionOf(failed));

        Assert.AreSequenceEqual(["A"], await MeasuredTargetsAsync());

        // The configuration may be valid if the worker caused the error.
        refusal = await Assert.ThrowsExactlyAsync<RequestRefusedException>(Coordinator.ReloadAsync);
        Assert.AreEqual(422, refusal.Status);

        Assert.AreEqual(
            "the process that sends the pings ended unexpectedly with the exit status 3 " +
            "(the recorder log may contain its output). The recorder continues to use the previous configuration. " +
            "Restart the recorder with `deriba stop` and `deriba start` to load the changed file",
            refusal.Message);
    }

    [TestMethod]
    public async Task A_reload_is_refused_while_another_one_runs()
    {
        await StartAsync(
            Configuration([]),
            InventedWorker.WhenFileExists(ReleasePath, Loaded(Configuration([Target("A")]))),
            Loaded(Configuration([])));

        Task<ReloadSummary> firstReload = await StartReloadAsync();

        RequestRefusedException refusal =
            await Assert.ThrowsExactlyAsync<RequestRefusedException>(() => RequestAsync("POST /v1/reload"));

        Assert.AreEqual(503, refusal.Status);
        Assert.AreEqual(
            "the recorder is already loading the configuration. Try again in a few seconds", refusal.Message);

        await File.WriteAllTextAsync(ReleasePath, "");
        Assert.AreSequenceEqual(["A"], (await firstReload).AddedTargetIdentifiers);
        Assert.AreSequenceEqual(["daemon_started", "configuration_reloaded"], EventKinds());
        Assert.AreSequenceEqual(["A"], (await Coordinator.ReloadAsync()).RemovedTargetIdentifiers);
    }

    // The records can already belong to the new configuration. The record reader requests them again later.
    [TestMethod]
    public async Task A_reload_does_not_take_the_records_of_the_worker()
    {
        Target[] targets = [Target("A"), Target("New")];

        await StartAsync(
            Configuration([Target("A")]),
            InventedWorker.WhenFileExists(ReleasePath, Loaded(Configuration(targets))));

        Task<ReloadSummary> reload = await StartReloadAsync();

        NextRecords records = NextRecords(
            TargetsRecord(MinuteStart(0), targets), Minute(1, TargetMinute("A", 0), TargetMinute("New", 0)));

        Assert.IsFalse(await Coordinator.HandleRecordsAsync(records));

        await File.WriteAllTextAsync(ReleasePath, "");
        await reload;
        Assert.IsTrue(await Coordinator.HandleRecordsAsync(records));
        IReadOnlyList<TargetStatus> statuses = (await Status.MeasurementsAsync()).TargetStatuses;
        Assert.AreSequenceEqual([60, 60], statuses.Select(status => status.PingCount));
    }

    [TestMethod]
    public async Task A_reload_does_not_delay_a_stop()
    {
        await StartAsync(Configuration([]), InventedWorker.Silence);
        Task<ReloadSummary> reload = await StartReloadAsync();
        var stopTime = Stopwatch.StartNew();
        await Coordinator.StopAsync();
        Assert.IsLessThan(TimeSpan.FromSeconds(2), stopTime.Elapsed);

        // The API responds with the status 503 to this error.
        ServiceEndedException ended = await Assert.ThrowsExactlyAsync<ServiceEndedException>(() => reload);
        Assert.IsNull(ended.InnerException);
    }

    // The alerts do not respond during an evaluation by a slow worker.
    [TestMethod]
    public async Task A_reload_waits_for_the_alerts_for_longer_than_other_requests()
    {
        var evaluationEnd = new TaskCompletionSource();
        evaluationMayEnd = evaluationEnd.Task;
        Task<bool> handling = await StartWithEvaluationAsync(Loaded(Configuration([])));
        Task<ReloadSummary> reload = await StartReloadAsync();
        await Assert.ThrowsExactlyAsync<TimeoutException>(Alerts.ActiveAlertsAsync);
        Assert.IsFalse(reload.IsCompleted);

        evaluationEnd.SetResult();
        Assert.IsTrue((await reload).Reloaded);
        Assert.IsTrue(await handling);
        Assert.IsTrue(Coordinator.IsRunning);
    }

    [TestMethod]
    public async Task A_busy_coordinator_does_not_delay_the_status()
    {
        Program.Answers("sampling.next", InventedWorker.WhenFileExists(ReleasePath, Records()));
        await StartAsync(Configuration([]));

        // The coordinator waits for the earlier records of the worker.
        Task<bool> handling = Coordinator.HandleRecordsAsync(NextRecords(TargetsRecord(MinuteStart(0))));
        await Waiting.UntilAsync(() => Program.ReceivedOperations().Contains("sampling.next"));

        ApiResponse response = await RequestAsync("GET /v1/status");
        Assert.IsFalse(handling.IsCompleted);
        Assert.AreEqual(200, response.Status);
        JsonNode status = JsonNode.Parse(response.Body)!;
        Assert.AreEqual(0, status["measured_target_count"]!.GetValue<int>());
        Assert.AreEqual("test", status["worker_version"]!.GetValue<string>());

        await File.WriteAllTextAsync(ReleasePath, "");
        Assert.IsTrue(await handling);
    }

    // Starts the services and records the start, as the API does after it has opened the socket. The worker answers
    // each reload with the next of the given answers.
    private async Task StartAsync(LoadedConfiguration configuration, params JsonNode[] reloadAnswers)
    {
        Program.Answers("configuration.load", [Loaded(configuration), .. reloadAnswers]);
        await StartOtherServicesAsync();
        await StartCoordinatorAsync();
        await Coordinator.RecordStartAsync();
    }

    // The order is the same as in the daemon.
    private async Task StartOtherServicesAsync()
    {
        foreach (Service service in new Service[] { EventLog, RunEvents, Status, Deliveries, Worker, Alerts })
        {
            await service.StartAsync(CancellationToken.None);
            startedServices.Push(service);
        }
    }

    private async Task StartCoordinatorAsync()
    {
        await Coordinator.StartAsync(CancellationToken.None);
        startedServices.Push(Coordinator);
    }

    // Starts the services with an alert and passes a minute to them. Returns the pending call as soon as the alerts are
    // being evaluated.
    private async Task<Task<bool>> StartWithEvaluationAsync(params JsonNode[] reloadAnswers)
    {
        Target target = Target("A") with { AlertNames = ["down"] };
        await StartAsync(Configuration([target], Alert("down")), reloadAnswers);
        long startedAt = Clock.StartOfMinute(Clock.NowUnixSeconds) - 60;

        Task<bool> handling = Coordinator.HandleRecordsAsync(
            NextRecords(TargetsRecord(startedAt, target), MinuteAt(startedAt, TargetMinute("A", 100))));

        await evaluationStarted.Task.WaitAsync(Waiting.Limit);
        return handling;
    }

    // Returns the pending reload as soon as the worker has received the request. The first request was sent at the
    // start.
    private async Task<Task<ReloadSummary>> StartReloadAsync()
    {
        Task<ReloadSummary> reload = Coordinator.ReloadAsync();

        await Waiting.UntilAsync(() =>
            Program.ReceivedOperations().Count(operation => operation == "configuration.load") == 2);

        return reload;
    }

    // Replaces the evaluation by the worker. A pattern matches if the latest minute has packet loss.
    private async Task<IReadOnlyList<PatternOutcome>> EvaluateAsync(IReadOnlyList<RequestedEvaluation> evaluations)
    {
        evaluationStarted.TrySetResult();
        await evaluationMayEnd;

        return
        [
            .. evaluations.Select(evaluation =>
                evaluation.Minutes[^1].LossPercent > 0 ? PatternOutcome.Matches : PatternOutcome.DoesNotMatch),
        ];
    }

    private Task<ApiResponse> RequestAsync(string endpoint)
    {
        return Endpoints.All.Single(one => one.ToString() == endpoint).Handle([]);
    }

    private async Task<IEnumerable<string>> MeasuredTargetsAsync()
    {
        return (await Status.MeasurementsAsync()).TargetStatuses.Select(status => status.Target.TargetIdentifier);
    }

    private IReadOnlyList<JsonNode> ReadEvents()
    {
        return [.. File.ReadAllLines(EventLogPath).Select(line => JsonNode.Parse(line)!)];
    }

    private IReadOnlyList<string> EventKinds()
    {
        return [.. ReadEvents().Select(KindOf)];
    }

    private static string KindOf(JsonNode recorderEvent)
    {
        return recorderEvent["event_kind"]!.GetValue<string>();
    }

    private static string DescriptionOf(JsonNode recorderEvent)
    {
        return recorderEvent["description"]!.GetValue<string>();
    }

    // Returns the answer to configuration.load.
    private static JsonObject Loaded(LoadedConfiguration configuration)
    {
        return InventedWorker.Result(JsonSerializer.SerializeToNode(configuration, Json.Types.LoadedConfiguration)!);
    }

    // Returns the answer to sampling.next.
    private static JsonObject Records(params IReadOnlyList<WorkerRecord> records)
    {
        return InventedWorker.Result(JsonSerializer.SerializeToNode(NextRecords(records), Json.Types.NextRecords)!);
    }

    // Returns a record of a kind that the daemon does not use, such as a route.
    private static WorkerRecord UnusedRecord(long unixSeconds)
    {
        return new WorkerRecord { RecordNumber = unixSeconds * 1000 };
    }

    private static FileStartedRecord FileStarted(double unixSeconds, Network network)
    {
        return new FileStartedRecord
        {
            RecordNumber = (long)(unixSeconds * 1000),
            UnixSeconds = unixSeconds,
            Targets = [],
            Network = network,
        };
    }
}
