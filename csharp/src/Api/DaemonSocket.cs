using System.Net.Sockets;

namespace Deribad.Api;

/// <summary>Checks whether a daemon listens on the Unix socket of the API.</summary>
internal static class DaemonSocket
{
    private static readonly TimeSpan ConnectTimeout = TimeSpan.FromSeconds(1);

    /// <summary>
    /// Throws a <see cref="StartRefusedException"/> if another daemon listens on the socket.
    /// </summary>
    public static async Task RefuseIfInUseAsync(string path)
    {
        if (await IsInUseAsync(path))
        {
            throw new StartRefusedException(
                $"another recorder is already running and uses the socket {path}. Stop it with `deriba stop`");
        }
    }

    /// <summary>
    /// Removes the socket file of a daemon that crashed. A new daemon could not listen on this path otherwise. Throws a
    /// <see cref="StartRefusedException"/> if another daemon listens on the socket.
    /// </summary>
    public static async Task RemoveStaleFileAsync(string path, ILogger logger)
    {
        if (!File.Exists(path))
        {
            return;
        }

        await RefuseIfInUseAsync(path);

        logger.LogInformation(
            "The recorder deletes the socket {Path}, which remains from an earlier recorder that ended unexpectedly.",
            Text.DescribePath(path));

        File.Delete(path);
    }

    private static async Task<bool> IsInUseAsync(string path)
    {
        using var socket = new Socket(AddressFamily.Unix, SocketType.Stream, ProtocolType.Unspecified);
        using var timeout = new CancellationTokenSource(ConnectTimeout);

        try
        {
            await socket.ConnectAsync(new UnixDomainSocketEndPoint(path), timeout.Token);
            return true;
        }
        catch (Exception error)
            when (error is SocketException or OperationCanceledException or ArgumentOutOfRangeException)
        {
            // The path is too long if the exception is an ArgumentOutOfRangeException. LocalApi reports this problem.
            return false;
        }
    }
}
