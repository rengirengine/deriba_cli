using System.Net;
using System.Net.Sockets;
using System.Text;
using System.Text.Json.Nodes;

namespace Deribad.Tests.Support;

/// <summary>The response of the API to a request. The head is the status line and the header lines.</summary>
internal sealed record HttpExchange(string Head, string Body)
{
    public int Status => int.Parse(Head.Split(' ')[1], System.Globalization.CultureInfo.InvariantCulture);

    public JsonNode Json => JsonNode.Parse(Body)!;

    public string ErrorMessage => Json["error_message"]!.GetValue<string>();

    /// <summary>Sends a request to a Unix socket, as <c>deriba</c> does.</summary>
    public static Task<HttpExchange> SendAsync(string socketPath, string method, string target, string body = "")
    {
        return SendAsync(new UnixDomainSocketEndPoint(socketPath), method, target, body);
    }

    public static Task<HttpExchange> SendAsync(
        EndPoint address, string method, string target, string body = "", string host = "localhost")
    {
        int length = Encoding.UTF8.GetByteCount(body);

        return SendTextAsync(
            address, $"{method} {target} HTTP/1.1\r\nHost: {host}\r\nContent-Length: {length}\r\n\r\n{body}");
    }

    /// <summary>
    /// Sends the text of a request, which can be invalid or incomplete, and reads until the daemon closes the
    /// connection. With <paramref name="closesSendingSide"/>, the daemon receives the end of the input directly after
    /// the request, as from <c>nc</c>.
    /// </summary>
    public static async Task<HttpExchange> SendTextAsync(
        EndPoint address, string request, bool closesSendingSide = false)
    {
        ProtocolType protocol = address is IPEndPoint ? ProtocolType.Tcp : ProtocolType.Unspecified;
        using var socket = new Socket(address.AddressFamily, SocketType.Stream, protocol);
        using var limit = new CancellationTokenSource(TimeSpan.FromSeconds(30));
        await socket.ConnectAsync(address, limit.Token);
        using var stream = new NetworkStream(socket);
        await stream.WriteAsync(Encoding.UTF8.GetBytes(request), limit.Token);

        if (closesSendingSide)
        {
            socket.Shutdown(SocketShutdown.Send);
        }

        using var reader = new StreamReader(stream);
        string response = await reader.ReadToEndAsync(limit.Token);
        string[] parts = response.Split("\r\n\r\n", 2);
        Assert.HasCount(2, parts, $"the response is incomplete: {response}");
        return new HttpExchange(parts[0], parts[1]);
    }
}
