using System.Net.Sockets;
using System.Text;
using System.Text.Json.Nodes;
using Deribad.Api;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Api;

/// <summary>Sends requests to <see cref="LocalApi"/> with endpoints that the tests define.</summary>
[TestClass]
public sealed class LocalApiTests : DirectoryTest
{
    private const string RecorderIsRestarting =
        "the recorder is stopping, or it is restarting its services after an internal error. " +
        "Try again in a few seconds";

    private static readonly ApiEndpoint Status = Endpoint(
        "GET", "/v1/status", _ => Document(200, new JsonObject { ["measured_target_count"] = 2 }));

    private readonly TestLog log = new();
    private readonly List<LocalApi> startedServices = [];

    private string SocketPath => PathOf("deribad.sock");

    [TestCleanup]
    public async Task StopServices()
    {
        foreach (LocalApi service in startedServices.Where(service => !service.ExecuteTask!.IsCompleted))
        {
            await service.StopAsync();
        }
    }

    [TestMethod]
    public async Task The_API_responds_on_its_socket_which_only_its_user_can_open()
    {
        var stopRequest = new TaskCompletionSource();

        await StartAsync(
            Status,
            Endpoint("POST", "/v1/reload", _ => throw new RequestRefusedException(422, "line 3: no such probe")),
            Endpoint("POST", "/v1/stop", _ => Document(202, new JsonObject { ["stopping"] = true }) with
            {
                AfterResponse = stopRequest.SetResult,
            }));

        HttpExchange status = await RequestAsync("GET", "/v1/status?verbose=1");
        Assert.StartsWith("HTTP/1.1 200 OK\r\n", status.Head);
        Assert.AreEqual("""{"measured_target_count":2}""", status.Body);

        HttpExchange reload = await RequestAsync("POST", "/v1/reload");
        Assert.StartsWith("HTTP/1.1 422 Unprocessable Entity\r\n", reload.Head);
        Assert.AreEqual("line 3: no such probe", reload.ErrorMessage);

        HttpExchange wrongMethod = await RequestAsync("GET", "/v1/stop");
        Assert.StartsWith("HTTP/1.1 405 Method Not Allowed\r\n", wrongMethod.Head);
        Assert.AreEqual("/v1/stop does not support the method GET. Use POST", wrongMethod.ErrorMessage);

        HttpExchange unknown = await RequestAsync("GET", "/nope");
        Assert.StartsWith("HTTP/1.1 404 Not Found\r\n", unknown.Head);

        Assert.AreEqual(
            "unknown endpoint GET /nope. The available endpoints are GET /v1/status, POST /v1/reload and POST /v1/stop",
            unknown.ErrorMessage);

        Assert.IsFalse(stopRequest.Task.IsCompleted);
        HttpExchange stop = await RequestAsync("POST", "/v1/stop");
        Assert.StartsWith("HTTP/1.1 202 Accepted\r\n", stop.Head);
        Assert.AreEqual("""{"stopping":true}""", stop.Body);
        await stopRequest.Task.WaitAsync(Waiting.Limit);

        Assert.AreEqual(UnixFileMode.UserRead | UnixFileMode.UserWrite, File.GetUnixFileMode(SocketPath));
    }

    [TestMethod]
    public async Task A_request_body_reaches_the_endpoint_and_a_wrong_method_is_refused_with_an_Allow_header()
    {
        List<string> receivedBodies = [];
        await StartAsync(AlertTest(receivedBodies));

        const string Body = """{"alert_name": "packetloss"}""";
        HttpExchange response = await RequestAsync("POST", "/v1/alerts/test", Body);
        Assert.StartsWith("HTTP/1.1 200 OK\r\n", response.Head);
        Assert.AreEqual("""{"deliveries":[]}""", response.Body);
        Assert.AreEqual(200, (await RequestAsync("POST", "/v1/alerts/test")).Status);
        Assert.AreSequenceEqual([Body, ""], receivedBodies);

        HttpExchange wrongMethod = await RequestAsync("GET", "/v1/alerts/test");
        Assert.StartsWith("HTTP/1.1 405 Method Not Allowed\r\n", wrongMethod.Head);
        Assert.Contains("Allow: POST", wrongMethod.Head.Split("\r\n"));
        Assert.AreEqual("/v1/alerts/test does not support the method GET. Use POST", wrongMethod.ErrorMessage);
        Assert.HasCount(2, receivedBodies);
    }

    // The daemon must not treat this body as empty, because an empty body selects all alerts.
    [TestMethod]
    public async Task A_chunked_request_body_reaches_the_endpoint()
    {
        List<string> receivedBodies = [];
        await StartAsync(AlertTest(receivedBodies));

        HttpExchange response = await SendTextAsync(
            "POST /v1/alerts/test HTTP/1.1\r\nHost: deribad\r\nTransfer-Encoding: chunked\r\n\r\n" +
            "f\r\n{\"alert_name\": \r\n" +
            "d\r\n\"packetloss\"}\r\n" +
            "0\r\n\r\n");

        Assert.AreEqual(200, response.Status, response.Body);
        Assert.AreSequenceEqual(["""{"alert_name": "packetloss"}"""], receivedBodies);
    }

    // The request contains only the header with the excessive length and no body. If the test sent a body that the
    // daemon does not read, the connection could be reset before the test receives the response.
    [TestMethod]
    public async Task A_client_can_close_its_sending_side_after_the_request()
    {
        List<string> receivedBodies = [];
        await StartAsync(Status, AlertTest(receivedBodies));
        var address = new UnixDomainSocketEndPoint(SocketPath);
        const string Get = "GET /v1/status HTTP/1.1\r\nHost: localhost\r\n\r\n";
        const string Post = "POST /v1/alerts/test HTTP/1.1\r\nHost: localhost\r\nContent-Length: 4\r\n\r\nbody";

        // The order in which the server notices the request and the end of the input varies.
        for (int attempt = 1; attempt <= 20; attempt++)
        {
            Assert.AreEqual(200, (await HttpExchange.SendTextAsync(address, Get, closesSendingSide: true)).Status);
            Assert.AreEqual(200, (await HttpExchange.SendTextAsync(address, Post, closesSendingSide: true)).Status);
        }

        Assert.HasCount(20, receivedBodies.Where(body => body == "body"));
    }

    // The client would otherwise report that its event was not recorded, although it is in the event log.
    [TestMethod]
    public async Task A_request_that_ends_during_the_stop_receives_its_response()
    {
        var mayEnd = new TaskCompletionSource();
        var isHandled = new TaskCompletionSource();

        LocalApi service = await StartAsync(new ApiEndpoint("POST", "/v1/events", async _ =>
        {
            isHandled.SetResult();
            await mayEnd.Task;
            return Document(200, new JsonObject { ["event_number"] = 1 });
        }));

        Task<HttpExchange> request = RequestAsync("POST", "/v1/events", "{}");
        await isHandled.Task.WaitAsync(Waiting.Limit);
        Task stop = service.StopAsync();
        await Task.Delay(50);
        mayEnd.SetResult();
        Assert.AreEqual("""{"event_number":1}""", (await request).Body);
        await stop.WaitAsync(Waiting.Limit);
    }

    [TestMethod]
    public async Task A_request_that_takes_longer_than_the_stop_receives_an_error()
    {
        var isHandled = new TaskCompletionSource();

        LocalApi service = await StartAsync(new ApiEndpoint("POST", "/v1/alerts/test", async _ =>
        {
            isHandled.SetResult();
            await Task.Delay(Waiting.Limit);
            return Document(200, []);
        }));

        Task<HttpExchange> request = RequestAsync("POST", "/v1/alerts/test", "{}");
        await isHandled.Task.WaitAsync(Waiting.Limit);
        await service.StopAsync().WaitAsync(Waiting.Limit);
        HttpExchange response = await request;
        Assert.AreEqual(503, response.Status);
        Assert.AreEqual(RecorderIsRestarting, response.ErrorMessage);
    }

    // Otherwise, `deriba` would report that the recorder ended unexpectedly.
    [TestMethod]
    public async Task A_stop_during_the_start_removes_the_socket()
    {
        using var stopRequest = new CancellationTokenSource();
        using var service = new LocalApi(SocketPath, [Status], stopRequest.CancelAsync, log);

        await Assert.ThrowsAsync<OperationCanceledException>(() => service.StartAsync(stopRequest.Token));
        Assert.IsFalse(File.Exists(SocketPath));
    }

    [TestMethod]
    public async Task A_connection_without_a_request_is_closed()
    {
        await StartAsync(Status);
        using var socket = new Socket(AddressFamily.Unix, SocketType.Stream, ProtocolType.Unspecified);
        await socket.ConnectAsync(new UnixDomainSocketEndPoint(SocketPath));
        Assert.AreEqual(0, await socket.ReceiveAsync(new byte[1]).WaitAsync(Waiting.Limit));
    }

    [TestMethod]
    public async Task A_request_body_that_is_too_large_is_refused()
    {
        List<string> receivedBodies = [];
        await StartAsync(AlertTest(receivedBodies));

        HttpExchange response = await SendTextAsync(
            "POST /v1/alerts/test HTTP/1.1\r\nHost: deribad\r\nContent-Length: 65537\r\n\r\n");

        Assert.AreEqual(413, response.Status);
        Assert.AreEqual("the request body is larger than 65536 bytes", response.ErrorMessage);
        Assert.IsEmpty(receivedBodies);
    }

    [TestMethod]
    public async Task A_recorder_that_is_busy_or_restarting_is_explained_in_a_sentence()
    {
        await StartAsync(
            Endpoint("GET", "/v1/status", _ => throw new TimeoutException()),
            Endpoint("POST", "/v1/reload", _ => throw new ServiceNotRunningException("Coordinator")),
            Endpoint("POST", "/v1/events", _ => throw new ServiceEndedException("EventLog", cause: null)));

        HttpExchange busy = await RequestAsync("GET", "/v1/status");
        Assert.StartsWith("HTTP/1.1 503 Service Unavailable\r\n", busy.Head);

        Assert.AreEqual(
            "the recorder did not respond in time, for example because it is still loading a changed configuration. " +
            "Try again in a minute",
            busy.ErrorMessage);

        foreach (string path in new[] { "/v1/reload", "/v1/events" })
        {
            HttpExchange restarting = await RequestAsync("POST", path);
            Assert.StartsWith("HTTP/1.1 503 Service Unavailable\r\n", restarting.Head);
            Assert.AreEqual(RecorderIsRestarting, restarting.ErrorMessage);
        }

        Assert.IsEmpty(log.Entries);
    }

    [TestMethod]
    public async Task An_internal_error_is_explained_in_the_recorder_log()
    {
        var crash = new InvalidOperationException("unexpected");

        await StartAsync(
            Endpoint("GET", "/metrics", _ => throw crash),
            Endpoint("GET", "/v1/status", _ => throw new ServiceEndedException("StatusService", crash)));

        foreach (string path in new[] { "/metrics", "/v1/status" })
        {
            HttpExchange response = await RequestAsync("GET", path);
            Assert.StartsWith("HTTP/1.1 500 Internal Server Error\r\n", response.Head);

            Assert.AreEqual(
                "the recorder could not respond because of an internal error, whose details are in the recorder log",
                response.ErrorMessage);
        }

        Assert.AreSequenceEqual(
            [
                "[error] The recorder could not respond to the request GET /metrics because of an internal error.",
                "[error] The recorder could not respond to the request GET /v1/status because of an internal error.",
            ],
            log.Entries);
    }

    [TestMethod]
    public async Task The_service_removes_a_stale_socket_file_and_refuses_to_run_twice_and_removes_its_own_file()
    {
        await File.WriteAllTextAsync(SocketPath, "left behind by a crashed recorder");
        LocalApi service = await StartAsync(Status);
        Assert.AreEqual(200, (await RequestAsync("GET", "/v1/status")).Status);

        StartRefusedException refusal =
            await Assert.ThrowsExactlyAsync<StartRefusedException>(() => StartAsync(Status));

        Assert.AreEqual(
            $"another recorder is already running and uses the socket {SocketPath}. Stop it with `deriba stop`",
            refusal.Message);

        Assert.AreEqual(200, (await RequestAsync("GET", "/v1/status")).Status);
        await service.StopAsync();
        Assert.IsFalse(File.Exists(SocketPath));
    }

    [TestMethod]
    public async Task A_request_waits_until_the_recorder_has_recorded_its_start()
    {
        Task<HttpExchange>? request = null;

        await StartAsync([Status], onListening: async () =>
        {
            request = RequestAsync("GET", "/v1/status");

            // Without the wait, the response would arrive within a few milliseconds.
            await Task.WhenAny(request, Task.Delay(200));
            Assert.IsFalse(request.IsCompleted);
        });

        Assert.AreEqual(200, (await request!).Status);
    }

    [TestMethod]
    public async Task A_socket_path_that_is_too_long_is_explained()
    {
        string path = PathOf(new string('x', 120) + ".sock");
        bool isStartRecorded = false;

        Task RecordStartAsync()
        {
            isStartRecorded = true;
            return Task.CompletedTask;
        }

        var service = new LocalApi(path, [], RecordStartAsync, log);

        StartRefusedException refusal =
            await Assert.ThrowsExactlyAsync<StartRefusedException>(() => service.StartAsync(CancellationToken.None));

        Assert.AreEqual(
            $"cannot open the socket {path}, because its path is too long. " +
            "The path may have at most 103 bytes on macOS and 107 bytes on Linux",
            refusal.Message);

        Assert.IsFalse(isStartRecorded);
    }

    [TestMethod]
    public async Task A_request_on_the_Unix_socket_can_have_every_Host_header()
    {
        await StartAsync(Status);
        var address = new UnixDomainSocketEndPoint(SocketPath);
        HttpExchange response = await HttpExchange.SendAsync(address, "GET", "/v1/status", host: "site.example");
        Assert.AreEqual(200, response.Status);
    }

    private static ApiEndpoint Endpoint(string method, string path, Func<string, ApiResponse> handle)
    {
        return new ApiEndpoint(method, path, async requestBody =>
        {
            await Task.Yield();
            return handle(Encoding.UTF8.GetString(requestBody));
        });
    }

    // Returns the endpoint for alert tests. It keeps the request bodies for the test.
    private static ApiEndpoint AlertTest(List<string> receivedBodies)
    {
        return Endpoint("POST", "/v1/alerts/test", requestBody =>
        {
            receivedBodies.Add(requestBody);
            return Document(200, new JsonObject { ["deliveries"] = new JsonArray() });
        });
    }

    private static ApiResponse Document(int status, JsonObject document)
    {
        return ApiResponse.FromDocument(status, document, Json.Types.JsonObject);
    }

    private Task<LocalApi> StartAsync(params IReadOnlyList<ApiEndpoint> endpoints)
    {
        return StartAsync(endpoints, onListening: () => Task.CompletedTask);
    }

    private async Task<LocalApi> StartAsync(IReadOnlyList<ApiEndpoint> endpoints, Func<Task> onListening)
    {
        var service = new LocalApi(SocketPath, endpoints, onListening, log);
        await service.StartAsync(CancellationToken.None);
        startedServices.Add(service);
        return service;
    }

    private Task<HttpExchange> RequestAsync(string method, string target, string body = "")
    {
        return HttpExchange.SendAsync(SocketPath, method, target, body);
    }

    private Task<HttpExchange> SendTextAsync(string request)
    {
        return HttpExchange.SendTextAsync(new UnixDomainSocketEndPoint(SocketPath), request);
    }
}
