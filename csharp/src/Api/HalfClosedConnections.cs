using System.IO.Pipelines;
using Microsoft.AspNetCore.Connections;
using Microsoft.AspNetCore.Server.Kestrel.Core;

namespace Deribad.Api;

/// <summary>
/// Permits clients to close their sending side after the request, as <c>nc -U</c> does at the end of its input. Kestrel
/// takes this as the end of the whole connection. It would discard the request without a response.
///
/// The class therefore passes the input to Kestrel through a second pipe, which does not end with the input of the
/// client. A request that is incomplete at this point ends through the time limits of the server.
/// </summary>
internal static class HalfClosedConnections
{
    public static void Permit(ListenOptions options)
    {
        options.Use(next => connection => HandleAsync(connection, next));
    }

    private static async Task HandleAsync(ConnectionContext connection, ConnectionDelegate next)
    {
        IDuplexPipe transport = connection.Transport;
        var input = new Pipe();
        connection.Transport = new Transport(input.Reader, transport.Output);
        connection.ConnectionClosed = CancellationToken.None;
        using var responseSent = new CancellationTokenSource();
        Task copying = CopyAsync(transport.Input, input.Writer, responseSent.Token);

        try
        {
            await next(connection);
        }
        finally
        {
            await responseSent.CancelAsync();
            await copying;
        }
    }

    private static async Task CopyAsync(PipeReader source, PipeWriter destination, CancellationToken responseSent)
    {
        try
        {
            // This reads the start of the request without removing it from the source.
            ReadResult start = await source.ReadAsync(responseSent);
            source.AdvanceTo(start.Buffer.Start);

            if (start is { IsCompleted: true, Buffer.IsEmpty: true })
            {
                // The client has closed the connection without a request.
                await destination.CompleteAsync();
                return;
            }

            await source.CopyToAsync(destination, responseSent);
        }
        catch (OperationCanceledException) when (responseSent.IsCancellationRequested)
        {
            // The connection does not need more input.
        }
        catch (Exception error) when (error is IOException or OperationCanceledException)
        {
            // The client has reset the connection, or the server ends it because the daemon is stopping.
            await destination.CompleteAsync(error);
        }
    }

    private sealed record Transport(PipeReader Input, PipeWriter Output) : IDuplexPipe;
}
