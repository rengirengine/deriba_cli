using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Measuring;
using Deribad.Services;

namespace Deribad.Api;

/// <summary>
/// The endpoints of the API.
/// <list type="bullet">
/// <item><c>GET /v1/status</c> returns the state of the daemon, and the targets with their latest minutes and active
/// alerts (<c>deriba status</c>).</item>
/// <item><c>POST /v1/stop</c> stops the daemon (<c>deriba stop</c>).</item>
/// <item><c>POST /v1/reload</c> reloads the configuration (<c>deriba reload</c>).</item>
/// <item><c>POST /v1/alerts/test</c> sends a test notification to each recipient of the alerts and returns the results
/// of the deliveries.</item>
/// <item><c>POST /v1/events</c> records an event of a client in the event log (see <see cref="ClientEvent"/>).</item>
/// <item><c>GET /metrics</c> returns the latest minutes of the targets in the text format of Prometheus.</item>
/// </list>
/// </summary>
internal sealed class ApiEndpoints
{
    private readonly EventLog eventLog;
    private readonly StatusService status;
    private readonly Worker worker;
    private readonly AlertService alerts;
    private readonly Coordinator coordinator;
    private readonly Func<bool> isServingMetrics;
    private readonly Action requestStop;

    /// <param name="eventLog">Records the events of clients.</param>
    /// <param name="status">Creates the status document.</param>
    /// <param name="worker">Describes the worker in the status.</param>
    /// <param name="alerts">Contains the active alerts and sends the test notifications.</param>
    /// <param name="coordinator">Reloads the configuration.</param>
    /// <param name="isServingMetrics">Returns true while the daemon listens on its metrics address.</param>
    /// <param name="requestStop">Stops the daemon.</param>
    public ApiEndpoints(
        EventLog eventLog,
        StatusService status,
        Worker worker,
        AlertService alerts,
        Coordinator coordinator,
        Func<bool> isServingMetrics,
        Action requestStop)
    {
        this.eventLog = eventLog;
        this.status = status;
        this.worker = worker;
        this.alerts = alerts;
        this.coordinator = coordinator;
        this.isServingMetrics = isServingMetrics;
        this.requestStop = requestStop;
        Metrics = new ApiEndpoint(HttpMethods.Get, "/metrics", _ => ReadMetricsAsync());

        All =
        [
            new ApiEndpoint(HttpMethods.Get, "/v1/status", _ => ReadStatusAsync()),
            new ApiEndpoint(HttpMethods.Post, "/v1/stop", _ => Task.FromResult(Stop())),
            new ApiEndpoint(HttpMethods.Post, "/v1/reload", _ => ReloadAsync()),
            new ApiEndpoint(HttpMethods.Post, "/v1/alerts/test", TestAlertsAsync),
            new ApiEndpoint(HttpMethods.Post, "/v1/events", RecordEventAsync),
            Metrics,
        ];
    }

    /// <summary>The endpoints on the Unix socket.</summary>
    public IReadOnlyList<ApiEndpoint> All { get; }

    /// <summary>The only endpoint on the TCP address.</summary>
    public ApiEndpoint Metrics { get; }

    /// <summary>
    /// Returns the alert name in the body of POST /v1/alerts/test, or null for all alerts. The body is empty, <c>{}</c>
    /// or <c>{"alert_name": "NAME"}</c>.
    /// </summary>
    public static string? ReadAlertName(byte[] requestBody)
    {
        if (requestBody.All(character => char.IsWhiteSpace((char)character)))
        {
            return null;
        }

        JsonObject? json;

        try
        {
            json = Json.ReadObject(requestBody);
        }
        catch (JsonException error)
        {
            throw new RequestRefusedException(
                StatusCodes.Status400BadRequest, $"the request body is not valid JSON ({error.Message.TrimEnd('.')})");
        }

        if (json is { Count: 0 })
        {
            return null;
        }

        return json is { Count: 1 } && Json.ReadString(json, "alert_name") is { } alertName
            ? alertName
            : throw new RequestRefusedException(
                StatusCodes.Status400BadRequest,
                """the request body must be {} or {"alert_name": "NAME"}, with the name of the alert as a string""");
    }

    private async Task<ApiResponse> ReadStatusAsync()
    {
        StatusDocument document = await status.DocumentAsync(
            await alerts.ActiveAlertsAsync(),
            worker.Description!.WorkerVersion,
            worker.Problem,
            isServingMetrics());

        return ApiResponse.FromDocument(StatusCodes.Status200OK, document, Json.Types.StatusDocument);
    }

    private async Task<ApiResponse> ReadMetricsAsync()
    {
        return ApiResponse.FromMetrics(
            Measuring.Metrics.Render(await status.MeasurementsAsync(), await alerts.ActiveAlertsAsync()));
    }

    // `deriba stop` waits until the process with this ID has exited.
    private ApiResponse Stop()
    {
        var document = new StopDocument(Stopping: true, Environment.ProcessId);

        return ApiResponse.FromDocument(StatusCodes.Status202Accepted, document, Json.Types.StopDocument) with
        {
            AfterResponse = requestStop,
        };
    }

    private async Task<ApiResponse> ReloadAsync()
    {
        return ApiResponse.FromDocument(
            StatusCodes.Status200OK, await coordinator.ReloadAsync(), Json.Types.ReloadSummary);
    }

    private async Task<ApiResponse> TestAlertsAsync(byte[] requestBody)
    {
        var document = new TestDeliveriesDocument(await alerts.TestAsync(ReadAlertName(requestBody)));
        return ApiResponse.FromDocument(StatusCodes.Status200OK, document, Json.Types.TestDeliveriesDocument);
    }

    // The response contains the event as it was recorded, including the time that the event log set.
    private async Task<ApiResponse> RecordEventAsync(byte[] requestBody)
    {
        JsonObject recorded = await eventLog.RecordAsync(ClientEvent.FromRequestBody(requestBody));

        return ApiResponse.FromDocument(
            StatusCodes.Status200OK, new RecordedEventDocument(recorded), Json.Types.RecordedEventDocument);
    }
}
