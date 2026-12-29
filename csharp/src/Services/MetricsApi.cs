using System.Globalization;
using System.Net;
using System.Net.Sockets;
using Deribad.Api;
using static System.FormattableString;

namespace Deribad.Services;

/// <summary>
/// Serves GET /metrics on the TCP address in <c>--metrics-address</c>, because Prometheus cannot scrape a Unix socket.
/// All users of the computer can connect to a TCP address, and other computers can do so when the address is 0.0.0.0.
/// Therefore, the service does not serve the other endpoints.
///
/// A laptop does not have this address on every network. The service then starts without a listener and tries again at
/// an interval, and the daemon measures in the meantime.
/// </summary>
/// <param name="address">
/// The address in the notation of a URL, for example 127.0.0.1:9375 or [::1]:9375.
/// </param>
/// <param name="endpoint">The endpoint GET /metrics.</param>
/// <param name="logger">The daemon log.</param>
internal sealed class MetricsApi(string address, ApiEndpoint endpoint, ILogger logger) : Service
{
    private volatile ApiServer? server;

    /// <summary>The interval between attempts to listen on an unavailable address. Tests shorten it.</summary>
    public TimeSpan RetryInterval { get; init; } = TimeSpan.FromSeconds(30);

    /// <summary>True while the service listens on its address.</summary>
    public bool IsListening => server is not null;

    public override async Task StartAsync(CancellationToken cancellationToken)
    {
        IPEndPoint endPoint = ParseAddress();

        if (await TryListenAsync(endPoint) is { } problem)
        {
            logger.LogWarning(
                "The recorder cannot serve GET /metrics on {Address}: {Problem}. " +
                "The recorder continues to measure and tries to use the address again every {Seconds} seconds.",
                address,
                problem,
                RetryInterval.TotalSeconds);
        }

        try
        {
            await base.StartAsync(cancellationToken);
        }
        catch (OperationCanceledException)
        {
            await StopAsync(CancellationToken.None);
            throw;
        }
    }

    public override async Task StopAsync(CancellationToken cancellationToken)
    {
        await base.StopAsync(cancellationToken);

        if (server is { } listening)
        {
            server = null;
            await listening.StopAsync();
        }
    }

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        IPEndPoint endPoint = ParseAddress();

        while (!IsListening)
        {
            await Task.Delay(RetryInterval, stoppingToken);
            await TryListenAsync(endPoint);
        }

        await WaitForStopAsync(stoppingToken);
    }

    // `deriba start` has already validated the address. IPEndPoint also accepts an address without a port.
    private IPEndPoint ParseAddress()
    {
        return IPEndPoint.TryParse(address, out IPEndPoint? endPoint)
            && address.EndsWith(Invariant($":{endPoint.Port}"), StringComparison.Ordinal)
                ? endPoint
                : throw new StartRefusedException(
                    $"cannot serve GET /metrics on {address}, because the address does not consist of an IP address " +
                    "and a port, such as 127.0.0.1:9375");
    }

    // Returns the reason why the address is unavailable, or null.
    private async Task<string?> TryListenAsync(IPEndPoint endPoint)
    {
        try
        {
            ApiServer started = await ApiServer.StartAsync(endPoint, [endpoint], logger);
            started.Open();
            server = started;
            logger.LogInformation("The recorder serves GET /metrics on {Address}.", address);
            return null;
        }
        catch (SocketException error) when (error.SocketErrorCode == SocketError.AddressNotAvailable)
        {
            return "this computer does not have the IP address at the moment";
        }
        catch (Exception error) when (error is IOException or SocketException)
        {
            return Text.DescribeError(error.InnerException ?? error);
        }
    }
}
