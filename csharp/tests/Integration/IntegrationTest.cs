using System.Net;
using System.Net.Sockets;
using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Programs;
using Deribad.Tests.Support;

namespace Deribad.Tests.Integration;

/// <summary>
/// Runs the complete daemon with the real Go worker, as <c>deriba start</c> does. <c>make test</c> builds the worker and
/// passes its path in DERIBA_TEST_WORKER_PROGRAM. A minute of the daemon is shortened to 2 seconds.
///
/// The targets are a local TCP service that is always available (Local.Up) and a closed port (Local.Down).
/// </summary>
public abstract class IntegrationTest : DirectoryTest, IDisposable
{
    private readonly TcpListener service = new(IPAddress.Loopback, 0);
    private readonly List<ChildProcess> startedProcesses = [];
    private ChildProcess? daemon;

    protected int OpenPort => ((IPEndPoint)service.LocalEndpoint).Port;

    protected int ClosedPort { get; } = FreePort();

    protected int MetricsPort { get; } = FreePort();

    protected string AlertProgram { get; private set; } = "";

    protected string ConfigurationPath => PathOf("config");

    protected string EventLogPath => PathOf("events.jsonl");

    protected string SocketPath => PathOf("deribad.sock");

    protected string DataDirectory => PathOf("deriba");

    /// <summary>The program that the daemon starts as its worker. A test can replace it.</summary>
    protected string WorkerProgram { get; set; } =
        Environment.GetEnvironmentVariable("DERIBA_TEST_WORKER_PROGRAM") ?? "";

    protected int DaemonProcessId => daemon!.Id;

    private protected Task<int> DaemonExit => daemon!.ExitStatus;

    [TestInitialize]
    public void PrepareDaemon()
    {
        if (WorkerProgram == "")
        {
            Assert.Inconclusive("DERIBA_TEST_WORKER_PROGRAM is not set (make test sets it to bin/deriba)");
        }

        service.Start();
        _ = AcceptConnectionsAsync();

        // The program writes each line with one call, because it can run at the same time for two targets. For a test
        // notification, the line ends with "test|".
        AlertProgram = WriteProgram("alert-program", $$"""
            #!/bin/sh
            line=$(printf '%s|' "$@")${DERIBA_ALERT_TEST:+test|}
            echo "$line" >> "{{PathOf("alerts.txt")}}"
            """);

        WriteConfiguration();
    }

    [TestCleanup]
    public void EndDaemon()
    {
        foreach (ChildProcess process in startedProcesses)
        {
            process.Kill();
            process.Dispose();
        }
    }

    public void Dispose()
    {
        service.Dispose();
        GC.SuppressFinalize(this);
    }

    /// <summary>
    /// Writes a configuration with the targets Local.Up and Local.Down. The pace is fixed, because a laptop on battery
    /// would otherwise ping only every five seconds.
    /// </summary>
    protected void WriteConfiguration(string edgeTrigger = "no", int? downPort = null, string otherTargets = "")
    {
        File.WriteAllText(ConfigurationPath, $"""
            *** Probes ***
            + TCPPing
            interval = 1
            pace = fixed
            timeout = 1

            *** Alerts ***
            to = |{AlertProgram}
            + down
            type = loss
            pattern = >50%
            edgetrigger = {edgeTrigger}

            *** Targets ***
            probe = TCPPing
            alerts = down
            + Local
            ++ Up
            host = 127.0.0.1
            port = {OpenPort}
            ++ Down
            host = 127.0.0.1
            port = {downPort ?? ClosedPort}
            {otherTargets}

            """);
    }

    /// <summary>Starts the daemon and waits until it responds.</summary>
    protected async Task StartDaemonAsync()
    {
        daemon = StartProcess();
        Task<string> output = new StreamReader(daemon.Output).ReadToEndAsync();
        await WaitForResponseAsync(output);
    }

    /// <summary>
    /// Starts a daemon whose standard output is a closed pipe. Each write to it fails, as on a full disk.
    /// </summary>
    protected async Task StartDaemonWithFailingOutputAsync()
    {
        daemon = StartProcess();
        daemon.Dispose();
        await WaitForResponseAsync(Task.FromResult(""));
    }

    /// <summary>Runs a daemon until it exits. Returns its exit status and its output.</summary>
    protected async Task<(int ExitStatus, string Output)> RunDaemonAsync()
    {
        ChildProcess process = StartProcess();
        string output = await new StreamReader(process.Output).ReadToEndAsync().WaitAsync(Waiting.Limit);
        return (await process.ExitStatus.WaitAsync(Waiting.Limit), output);
    }

    /// <summary>Stops the daemon with SIGTERM, as the service managers do.</summary>
    protected async Task StopDaemonAsync()
    {
        SendSignal("TERM", DaemonProcessId);
        Assert.AreEqual(0, await DaemonExit.WaitAsync(Waiting.Limit));
    }

    /// <summary>Returns the process ID of the worker, which is a child process of the daemon.</summary>
    protected async Task<int> WorkerProcessIdAsync()
    {
        string program = ExternalProgram.Find("ps")!;
        using var list = ChildProcess.Start(program, ["-A", "-o", "pid=", "-o", "ppid=", "-o", "args="], "/dev/null");
        string output = await new StreamReader(list.Output).ReadToEndAsync();

        return output.Split('\n')
            .Select(line => line.Split(' ', StringSplitOptions.RemoveEmptyEntries))
            .Where(columns => columns.Length > 3 && columns[1] == $"{DaemonProcessId}" && columns[^1] == "worker")
            .Select(columns => int.Parse(columns[0], System.Globalization.CultureInfo.InvariantCulture))
            .Single();
    }

    private protected Task<HttpExchange> RequestAsync(string method, string target, string body = "")
    {
        return HttpExchange.SendAsync(SocketPath, method, target, body);
    }

    private protected Task<HttpExchange> RequestMetricsAddressAsync(string method, string target)
    {
        return HttpExchange.SendAsync(new IPEndPoint(IPAddress.Loopback, MetricsPort), method, target);
    }

    /// <summary>
    /// Waits for a minute that ended at or after the given time, and returns the status.
    /// </summary>
    protected Task<JsonNode> StatusAfterAsync(long unixSeconds)
    {
        return StatusWhenAsync(status => (long?)status["measured_until_unix_seconds"] >= unixSeconds);
    }

    /// <summary>Waits until the status meets a condition, and returns it.</summary>
    protected Task<JsonNode> StatusWhenAsync(Func<JsonNode, bool> isExpected)
    {
        return Waiting.ForAsync(async () =>
        {
            HttpExchange response = await RequestAsync("GET", "/v1/status");
            Assert.AreEqual(200, response.Status, response.Body);
            return isExpected(response.Json) ? response.Json : null;
        });
    }

    /// <summary>Waits until the alert program has run, and returns the first line that it wrote.</summary>
    protected Task<string> FirstAlertLineAsync()
    {
        return Waiting.ForAsync(() => AlertLines() is [string first, ..] ? first : null);
    }

    protected IReadOnlyList<string> AlertLines()
    {
        return File.Exists(PathOf("alerts.txt")) ? File.ReadAllLines(PathOf("alerts.txt")) : [];
    }

    /// <summary>Returns the events in the event log. A line that is not valid JSON is omitted.</summary>
    protected IReadOnlyList<JsonNode> ReadEvents()
    {
        List<JsonNode> events = [];

        foreach (string line in File.ReadAllLines(EventLogPath))
        {
            try
            {
                events.Add(JsonNode.Parse(line)!);
            }
            catch (JsonException)
            {
                // A previous run left an incomplete line.
            }
        }

        return events;
    }

    protected IReadOnlyList<string> EventKinds()
    {
        return [.. ReadEvents().Select(one => (string)one["event_kind"]!)];
    }

    /// <summary>
    /// The event kinds without the messages of the alert <c>down</c>. The recorder repeats this alert after each
    /// minute, so their number depends on the speed of the computer.
    /// </summary>
    protected IEnumerable<string> EventKindsWithoutAlerts()
    {
        return EventKinds().Where(kind => kind != "alert_matched");
    }

    private static int FreePort()
    {
        using var listener = new TcpListener(IPAddress.Loopback, 0);
        listener.Start();
        return ((IPEndPoint)listener.LocalEndpoint).Port;
    }

    // DERIBA_TEST_DAEMON_PROGRAM selects another executable, such as the one of a release.
    private ChildProcess StartProcess()
    {
        string program = Environment.GetEnvironmentVariable("DERIBA_TEST_DAEMON_PROGRAM")
            ?? Path.Combine(AppContext.BaseDirectory, "deribad");

        var environment = new Dictionary<string, string>
        {
            ["DERIBA_TEST_MINUTE_SECONDS"] = "2",
            ["DERIBA_CONFIG"] = ConfigurationPath,
            ["DERIBA_DEFAULT_DATA_DIRECTORY"] = DataDirectory,
            ["DERIBA_DAEMON_SOCKET"] = SocketPath,
            ["DERIBA_EVENT_LOG"] = EventLogPath,
            ["DERIBA_STATE_DIRECTORY"] = TestDirectory,
            ["DERIBA_WORKER_PROGRAM"] = WorkerProgram,
            ["DERIBA_METRICS_ADDRESS"] = $"127.0.0.1:{MetricsPort}",
        };

        var process = ChildProcess.Start(program, ["start"], "/dev/null", environment);
        startedProcesses.Add(process);
        return process;
    }

    private async Task WaitForResponseAsync(Task<string> output)
    {
        await Waiting.ForAsync(async () =>
        {
            Assert.IsFalse(DaemonExit.IsCompleted, DaemonExit.IsCompleted ? await output : "");

            try
            {
                return await RequestAsync("GET", "/v1/status");
            }
            catch (SocketException)
            {
                return null;
            }
        });
    }

    private async Task AcceptConnectionsAsync()
    {
        try
        {
            while (true)
            {
                using Socket connection = await service.AcceptSocketAsync();
            }
        }
        catch (Exception error) when (error is SocketException or ObjectDisposedException)
        {
            // The test has ended.
        }
    }
}
