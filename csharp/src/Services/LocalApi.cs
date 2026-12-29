using System.Net.Sockets;
using Deribad.Api;

namespace Deribad.Services;

/// <summary>
/// Serves the API of the daemon, which is HTTP over a Unix socket with mode 0600.
///
/// The service calls <paramref name="onListening"/> after it has opened the socket and before it answers requests. The
/// daemon records its start in this function, so a daemon that cannot open its socket does not record a start.
/// </summary>
internal sealed class LocalApi(
    string socketPath, IReadOnlyList<ApiEndpoint> endpoints, Func<Task> onListening, ILogger logger) : Service
{
    private ApiServer? server;

    public override async Task StartAsync(CancellationToken cancellationToken)
    {
        await DaemonSocket.RemoveStaleFileAsync(socketPath, logger);

        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(socketPath)!);
            server = await ApiServer.StartAsync(new UnixDomainSocketEndPoint(socketPath), endpoints, logger);
        }
        catch (ArgumentOutOfRangeException)
        {
            throw new StartRefusedException(
                $"cannot open the socket {socketPath}, because its path is too long. " +
                "The path may have at most 103 bytes on macOS and 107 bytes on Linux");
        }
        catch (Exception error) when (error is IOException or SocketException or UnauthorizedAccessException)
        {
            throw new StartRefusedException($"cannot open the socket {socketPath}: {Text.DescribeError(error)}");
        }

        try
        {
            await onListening();
            server.Open();
            await base.StartAsync(cancellationToken);
        }
        catch (Exception)
        {
            await server.StopAsync();
            throw;
        }
    }

    // Kestrel removes the socket file.
    public override async Task StopAsync(CancellationToken cancellationToken)
    {
        await server!.StopAsync();
        await base.StopAsync(cancellationToken);
    }

    protected override Task ExecuteAsync(CancellationToken stoppingToken)
    {
        return WaitForStopAsync(stoppingToken);
    }
}
