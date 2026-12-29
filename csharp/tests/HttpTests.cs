using System.Net;
using System.Net.Sockets;
using System.Text.Json.Nodes;
using Deribad.Api;
using Deribad.Tests.Support;

namespace Deribad.Tests;

/// <summary>Tests the routes, the check of the Host header and the format of the responses.</summary>
[TestClass]
public sealed class HttpTests : DirectoryTest
{
    private const string UnusualHost =
        "the Host header of the request must contain an IP address or localhost, which prevents websites from " +
        "reading the metrics through a browser. Use the IP address in the URL";

    // The tests replace the handlers of the endpoints, so the endpoints do not need the services of the daemon.
    private static readonly ApiEndpoints Endpoints =
        new(null!, null!, null!, null!, null!, isServingMetrics: () => true, requestStop: () => { });

    private readonly List<ApiServer> servers = [];

    private UnixDomainSocketEndPoint SocketAddress => new(PathOf("socket"));

    [TestCleanup]
    public async Task StopServers()
    {
        foreach (ApiServer server in servers)
        {
            await server.StopAsync();
        }
    }

    [TestMethod]
    public async Task Every_endpoint_is_routed_and_wrong_methods_and_unknown_paths_are_described()
    {
        string[] names = [.. Endpoints.All.Select(endpoint => endpoint.ToString())];

        Assert.AreSequenceEqual(
            [
                "GET /v1/status",
                "POST /v1/stop",
                "POST /v1/reload",
                "POST /v1/alerts/test",
                "POST /v1/events",
                "GET /metrics",
            ],
            names);

        EndPoint address = await ServeNamesAsync(SocketAddress, Endpoints.All);

        foreach (ApiEndpoint endpoint in Endpoints.All)
        {
            HttpExchange exchange = await HttpExchange.SendAsync(address, endpoint.Method, endpoint.Path);
            Assert.AreEqual(200, exchange.Status);
            Assert.AreEqual(endpoint.ToString(), exchange.Body);
        }

        HttpExchange wrongMethod = await HttpExchange.SendAsync(address, "GET", "/v1/stop");
        Assert.AreEqual(405, wrongMethod.Status);
        Assert.AreEqual("/v1/stop does not support the method GET. Use POST", wrongMethod.ErrorMessage);
        Assert.Contains("Allow: POST", HeaderLines(wrongMethod));

        HttpExchange unknownPath = await HttpExchange.SendAsync(address, "GET", "/v2/status");
        Assert.AreEqual(404, unknownPath.Status);

        Assert.AreEqual(
            "unknown endpoint GET /v2/status. The available endpoints are GET /v1/status, POST /v1/stop, " +
            "POST /v1/reload, POST /v1/alerts/test, POST /v1/events and GET /metrics",
            unknownPath.ErrorMessage);
    }

    [TestMethod]
    public async Task An_address_that_serves_GET_metrics_alone_does_not_serve_any_other_endpoint()
    {
        EndPoint address = await ServeNamesAsync(SocketAddress, [Endpoints.Metrics]);
        Assert.AreEqual("GET /metrics", (await HttpExchange.SendAsync(address, "GET", "/metrics")).Body);

        HttpExchange wrongMethod = await HttpExchange.SendAsync(address, "POST", "/metrics");
        Assert.AreEqual(405, wrongMethod.Status);
        Assert.AreEqual("/metrics does not support the method POST. Use GET", wrongMethod.ErrorMessage);
        Assert.Contains("Allow: GET", HeaderLines(wrongMethod));

        HttpExchange otherEndpoint = await HttpExchange.SendAsync(address, "POST", "/v1/stop");
        Assert.AreEqual(404, otherEndpoint.Status);

        Assert.AreEqual(
            "unknown endpoint POST /v1/stop. The only available endpoint is GET /metrics", otherEndpoint.ErrorMessage);
    }

    [TestMethod]
    [DataRow("127.0.0.1")]
    [DataRow("::1")]
    public async Task A_loopback_address_answers_only_requests_whose_Host_header_is_an_IP_address_or_localhost(
        string listenAddress)
    {
        EndPoint address = await ServeNamesAsync(FindFreeAddress(IPAddress.Parse(listenAddress)), [Endpoints.Metrics]);

        foreach (string host in new[]
            { "127.0.0.1:9375", "127.0.0.1", "[::1]:9375", "[::1]", "localhost:9375", "LOCALHOST" })
        {
            HttpExchange exchange = await HttpExchange.SendAsync(address, "GET", "/metrics", host: host);
            Assert.AreEqual(200, exchange.Status, host);
        }

        foreach (string host in new[]
            { "site.example:9375", "site.example", "127.0.0.1.site.example", "localhost.site.example", "" })
        {
            HttpExchange exchange = await HttpExchange.SendAsync(address, "GET", "/metrics", host: host);
            Assert.AreEqual(403, exchange.Status, host);
            Assert.AreEqual(UnusualHost, exchange.ErrorMessage);
        }

        // Kestrel itself refuses a header that is not a valid host name.
        HttpExchange invalidHost = await HttpExchange.SendAsync(address, "GET", "/metrics", host: "a b");
        Assert.AreEqual(400, invalidHost.Status);
        Assert.AreEqual("", invalidHost.Body);
    }

    [TestMethod]
    public async Task A_Host_header_that_is_not_valid_UTF_8_is_refused()
    {
        IPEndPoint address = FindFreeAddress(IPAddress.Loopback);
        await ServeNamesAsync(address, [Endpoints.Metrics]);

        foreach (byte[] host in new byte[][] { [255], [.. "127.0.0.1"u8, 0xC3] })
        {
            byte[] request = [.. "GET /metrics HTTP/1.1\r\nHost: "u8, .. host, .. "\r\n\r\n"u8];
            using var client = new TcpClient();
            await client.ConnectAsync(address);
            await client.GetStream().WriteAsync(request);
            using var response = new StreamReader(client.GetStream());
            Assert.AreEqual("HTTP/1.1 400 Bad Request", await response.ReadLineAsync().WaitAsync(Waiting.Limit));
        }
    }

    [TestMethod]
    [DataRow("0.0.0.0", "127.0.0.1")]
    [DataRow("::", "::1")]
    public async Task Other_addresses_answer_requests_with_every_Host_header_as_for_the_name_of_a_container(
        string listenAddress, string clientAddress)
    {
        IPEndPoint address = FindFreeAddress(IPAddress.Parse(listenAddress));
        await ServeNamesAsync(address, [Endpoints.Metrics]);

        HttpExchange exchange = await HttpExchange.SendAsync(
            new IPEndPoint(IPAddress.Parse(clientAddress), address.Port), "GET", "/metrics", host: "deriba:9375");

        Assert.AreEqual(200, exchange.Status);
    }

    [TestMethod]
    public async Task Responses_carry_their_JSON_length_and_close_the_connection()
    {
        ApiResponse response = ApiResponse.FromDocument(200, new JsonObject { ["ok"] = true }, Json.Types.JsonObject);
        EndPoint address = await ServeAsync(SocketAddress, new ApiEndpoint("GET", "/", _ => Task.FromResult(response)));
        HttpExchange exchange = await HttpExchange.SendAsync(address, "GET", "/");
        Assert.StartsWith("HTTP/1.1 200 OK\r\n", exchange.Head);
        AssertHeaders(exchange, "Content-Type: application/json", "Content-Length: 11", "Connection: close");
        Assert.AreEqual("""{"ok":true}""", exchange.Body);
    }

    [TestMethod]
    public async Task A_response_carries_the_Allow_header_in_addition_to_the_others()
    {
        EndPoint address = await ServeNamesAsync(SocketAddress, [Endpoints.Metrics]);
        HttpExchange exchange = await HttpExchange.SendAsync(address, "POST", "/metrics");
        Assert.StartsWith("HTTP/1.1 405 Method Not Allowed\r\n", exchange.Head);

        AssertHeaders(
            exchange,
            "Content-Type: application/json",
            $"Content-Length: {exchange.Body.Length}",
            "Connection: close",
            "Allow: GET");
    }

    [TestMethod]
    public async Task A_text_response_has_the_content_type_of_Prometheus()
    {
        ApiResponse response = ApiResponse.FromMetrics("up 1\n");
        EndPoint address = await ServeAsync(SocketAddress, new ApiEndpoint("GET", "/", _ => Task.FromResult(response)));
        HttpExchange exchange = await HttpExchange.SendAsync(address, "GET", "/");

        AssertHeaders(
            exchange,
            "Content-Type: text/plain; version=0.0.4; charset=utf-8",
            "Content-Length: 5",
            "Connection: close");

        Assert.AreEqual("up 1\n", exchange.Body);
    }

    // Each endpoint responds with its method and its path.
    private Task<EndPoint> ServeNamesAsync(EndPoint address, IReadOnlyList<ApiEndpoint> endpoints)
    {
        return ServeAsync(
            address,
            [
                .. endpoints.Select(endpoint => endpoint with
                {
                    Handle = _ => Task.FromResult(ApiResponse.FromMetrics(endpoint.ToString())),
                }),
            ]);
    }

    // Serves the endpoints until the end of the test and returns the address.
    private async Task<EndPoint> ServeAsync(EndPoint address, params ApiEndpoint[] endpoints)
    {
        ApiServer server = await ApiServer.StartAsync(address, endpoints, new TestLog());
        servers.Add(server);
        server.Open();
        return address;
    }

    // Returns the address with a port that no program uses at the moment.
    private static IPEndPoint FindFreeAddress(IPAddress address)
    {
        using var listener = new TcpListener(address, 0);
        listener.Start();
        return (IPEndPoint)listener.LocalEndpoint;
    }

    private static IEnumerable<string> HeaderLines(HttpExchange exchange)
    {
        return exchange.Head.Split("\r\n").Skip(1);
    }

    // The order of the headers has no meaning. Kestrel adds the time of the response.
    private static void AssertHeaders(HttpExchange exchange, params string[] expected)
    {
        Assert.AreSequenceEqual(
            expected.Order(StringComparer.Ordinal),
            HeaderLines(exchange).Where(line => !line.StartsWith("Date: ", StringComparison.Ordinal))
                .Order(StringComparer.Ordinal));
    }
}
