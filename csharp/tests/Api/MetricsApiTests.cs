using System.Net;
using System.Net.Sockets;
using Deribad.Api;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Api;

[TestClass]
public sealed class MetricsApiTests
{
    private const string Metrics = "deriba_up 1\n";

    private static readonly ApiEndpoint Endpoint =
        new("GET", "/metrics", _ => Task.FromResult(ApiResponse.FromMetrics(Metrics)));

    private readonly TestLog log = new();
    private readonly List<MetricsApi> startedServices = [];

    [TestCleanup]
    public async Task StopServices()
    {
        foreach (MetricsApi service in startedServices)
        {
            await service.StopAsync();
        }
    }

    [TestMethod]
    public async Task The_address_serves_only_GET_metrics_so_that_nobody_can_stop_the_recorder_through_it()
    {
        IPEndPoint address = await StartOnFreeAddressAsync();
        await AssertServesMetricsAsync(address);

        HttpExchange stop = await HttpExchange.SendAsync(address, "POST", "/v1/stop");
        Assert.StartsWith("HTTP/1.1 404 Not Found\r\n", stop.Head);

        Assert.AreEqual(
            "unknown endpoint POST /v1/stop. The only available endpoint is GET /metrics", stop.ErrorMessage);

        Assert.AreEqual(404, (await HttpExchange.SendAsync(address, "GET", "/v1/status")).Status);
    }

    [TestMethod]
    public async Task A_website_cannot_read_the_metrics_through_a_name_of_its_own_that_points_to_this_computer()
    {
        IPEndPoint address = await StartOnFreeAddressAsync();

        HttpExchange response =
            await HttpExchange.SendAsync(address, "GET", "/metrics", host: $"127.0.0.1:{address.Port}");

        Assert.AreEqual(200, response.Status);
        Assert.AreEqual(Metrics, response.Body);

        HttpExchange refused =
            await HttpExchange.SendAsync(address, "GET", "/metrics", host: $"site.example:{address.Port}");

        Assert.StartsWith("HTTP/1.1 403 Forbidden\r\n", refused.Head);

        Assert.AreEqual(
            "the Host header of the request must contain an IP address or localhost, which prevents websites from " +
            "reading the metrics through a browser. Use the IP address in the URL",
            refused.ErrorMessage);
    }

    [TestMethod]
    public async Task A_connection_that_the_client_resets_does_not_end_the_server()
    {
        IPEndPoint address = await StartOnFreeAddressAsync();

        using (var client = new TcpClient { LingerState = new LingerOption(true, 0) })
        {
            await client.ConnectAsync(address);
        }

        await AssertServesMetricsAsync(address);
    }

    [TestMethod]
    [DataRow("localhost:9375")]
    [DataRow("127.0.0.1")]
    public async Task An_address_that_is_not_an_IP_address_with_a_port_is_explained(string address)
    {
        var service = new MetricsApi(address, Endpoint, log);

        StartRefusedException refusal =
            await Assert.ThrowsExactlyAsync<StartRefusedException>(() => service.StartAsync(CancellationToken.None));

        Assert.AreEqual(
            $"cannot serve GET /metrics on {address}, because the address does not consist of an IP address and a " +
            "port, such as 127.0.0.1:9375",
            refusal.Message);
    }

    [TestMethod]
    public async Task The_service_starts_without_its_address_and_listens_on_it_as_soon_as_it_is_available()
    {
        using var occupyingListener = new TcpListener(IPAddress.Loopback, 0);
        occupyingListener.Start();
        var address = (IPEndPoint)occupyingListener.LocalEndpoint;
        MetricsApi service = await StartAsync(address.ToString(), retryIntervalMilliseconds: 10);

        // Several attempts fail during this time. The service does not report them, so the test cannot wait for them.
        await Task.Delay(100);
        Assert.IsFalse(service.IsListening);
        Assert.IsFalse(service.ExecuteTask!.IsCompleted);

        occupyingListener.Stop();
        await Waiting.UntilAsync(() => service.IsListening);
        await AssertServesMetricsAsync(address);

        Assert.HasCount(2, log.Entries);

        Assert.StartsWith(
            $"[warning] The recorder cannot serve GET /metrics on {address}: address already in use. " +
            "The recorder continues to measure and tries to use the address again every ",
            log.Entries[0]);

        Assert.AreEqual($"[information] The recorder serves GET /metrics on {address}.", log.Entries[1]);

        await service.StopAsync();
        Assert.IsFalse(service.IsListening);
    }

    // The address is reserved for documentation, so no computer has it. The test does not send data to it.
    [TestMethod]
    public async Task The_service_starts_with_an_address_of_another_network()
    {
        MetricsApi service = await StartAsync("192.0.2.1:9375", retryIntervalMilliseconds: 30_000);
        Assert.IsFalse(service.IsListening);

        Assert.AreSequenceEqual(
            [
                "[warning] The recorder cannot serve GET /metrics on 192.0.2.1:9375: " +
                "this computer does not have the IP address at the moment. " +
                "The recorder continues to measure and tries to use the address again every 30 seconds.",
            ],
            log.Entries);
    }

    private static async Task AssertServesMetricsAsync(IPEndPoint address)
    {
        HttpExchange response = await HttpExchange.SendAsync(address, "GET", "/metrics");
        Assert.StartsWith("HTTP/1.1 200 OK\r\n", response.Head);
        Assert.AreEqual(Metrics, response.Body);
    }

    private async Task<IPEndPoint> StartOnFreeAddressAsync()
    {
        IPEndPoint address;

        // The operating system selects a free port for this listener.
        using (var listener = new TcpListener(IPAddress.Loopback, 0))
        {
            listener.Start();
            address = (IPEndPoint)listener.LocalEndpoint;
        }

        // Another test can use the port for a moment. The service then listens on it afterwards.
        MetricsApi service = await StartAsync(address.ToString(), retryIntervalMilliseconds: 10);
        await Waiting.UntilAsync(() => service.IsListening);
        return address;
    }

    private async Task<MetricsApi> StartAsync(string address, int retryIntervalMilliseconds)
    {
        var service = new MetricsApi(address, Endpoint, log)
        {
            RetryInterval = TimeSpan.FromMilliseconds(retryIntervalMilliseconds),
        };

        await service.StartAsync(CancellationToken.None);
        startedServices.Add(service);
        return service;
    }
}
