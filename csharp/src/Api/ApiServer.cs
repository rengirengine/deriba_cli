using System.Net;
using System.Net.Sockets;
using Deribad.Services;
using Microsoft.AspNetCore.Server.Kestrel.Core;
using Microsoft.AspNetCore.Server.Kestrel.Transport.Sockets;

namespace Deribad.Api;

/// <summary>
/// An HTTP server for one address. It uses Kestrel, the web server of ASP.NET Core, which reads the requests and
/// enforces their limits. Each connection is closed after its response.
/// </summary>
internal sealed class ApiServer
{
    private const int MaximumBodyBytes = 65_536;

    private const UnixFileMode PrivateFile = UnixFileMode.UserRead | UnixFileMode.UserWrite;

    // The time in which a client must send its headers, and then its body.
    private static readonly TimeSpan ReadTimeout = TimeSpan.FromSeconds(5);

    // The time for the last responses when the server stops. A request that does not end within the first half of it
    // receives an error. Without this wait, a client would receive an error for an event that is then still recorded.
    private static readonly TimeSpan StopTimeout = TimeSpan.FromSeconds(1);
    private static readonly TimeSpan LastRequestsTimeout = StopTimeout / 2;

    private readonly IReadOnlyList<ApiEndpoint> endpoints;
    private readonly ILogger logger;
    private readonly WebApplication application;

    // The result is false if the server is stopped before it was opened.
    private readonly TaskCompletionSource<bool> opened = new(TaskCreationOptions.RunContinuationsAsynchronously);
    private readonly TaskCompletionSource stopping = new(TaskCreationOptions.RunContinuationsAsynchronously);

    private ApiServer(EndPoint address, IReadOnlyList<ApiEndpoint> endpoints, ILogger logger)
    {
        this.endpoints = endpoints;
        this.logger = logger;

        // An empty builder does not read settings from files and environment variables, unlike the other builders.
        WebApplicationBuilder builder = WebApplication.CreateEmptyBuilder(new WebApplicationOptions());
        builder.Services.AddRoutingCore();

        // The default lifetime would stop this server after a signal. The supervisor stops it in order.
        builder.Services.AddSingleton<IHostLifetime, SupervisedLifetime>();
        builder.WebHost.UseKestrelCore();
        builder.WebHost.UseSockets(options => options.CreateBoundListenSocket = CreateListenSocket);

        builder.WebHost.ConfigureKestrel(options =>
        {
            options.AddServerHeader = false;
            options.Limits.MaxRequestBodySize = MaximumBodyBytes;
            options.Limits.RequestHeadersTimeout = ReadTimeout;
            // This limits the time until the first byte of a request.
            options.Limits.KeepAliveTimeout = ReadTimeout;

            options.Listen(address, listenOptions =>
            {
                listenOptions.Protocols = HttpProtocols.Http1;
                HalfClosedConnections.Permit(listenOptions);
            });
        });

        application = builder.Build();

        // Routing sets the status 404 or 405 without a body for a request that matches no endpoint.
        application.UseStatusCodePages(
            context => WriteAsync(context.HttpContext, DescribeUnknownEndpoint(context.HttpContext)));

        if (address is IPEndPoint { Address: var ipAddress } && IPAddress.IsLoopback(ipAddress))
        {
            application.Use(CheckHostAsync);
        }

        foreach (ApiEndpoint endpoint in endpoints)
        {
            application.MapMethods(
                endpoint.Path, [endpoint.Method], (RequestDelegate)(context => AnswerAsync(context, endpoint)));
        }
    }

    /// <summary>
    /// Listens on the address. The server answers its first request after <see cref="Open"/>. Throws an
    /// <see cref="IOException"/> or a <see cref="SocketException"/> if the address is not available.
    /// </summary>
    public static async Task<ApiServer> StartAsync(
        EndPoint address, IReadOnlyList<ApiEndpoint> endpoints, ILogger logger)
    {
        var server = new ApiServer(address, endpoints, logger);

        try
        {
            await server.application.StartAsync();
            return server;
        }
        catch (Exception)
        {
            await server.application.DisposeAsync();
            throw;
        }
    }

    /// <summary>Permits the server to answer requests.</summary>
    public void Open()
    {
        opened.TrySetResult(true);
    }

    /// <summary>
    /// Closes the listener and waits a short time for the requests that are still being handled.
    /// </summary>
    public async Task StopAsync()
    {
        opened.TrySetResult(false);
        using var limit = new CancellationTokenSource(StopTimeout);
        Task stop = application.StopAsync(limit.Token);
        await Task.WhenAny(stop, Task.Delay(LastRequestsTimeout));
        stopping.TrySetResult();
        await stop;
        await application.DisposeAsync();
    }

    // Only the user who runs the daemon can open its Unix socket.
    private static Socket CreateListenSocket(EndPoint address)
    {
        Socket socket = SocketTransportOptions.CreateDefaultBoundListenSocket(address);

        if (address is UnixDomainSocketEndPoint)
        {
            File.SetUnixFileMode(address.ToString()!, PrivateFile);
        }

        return socket;
    }

    // The owner of a website can resolve a domain name to a loopback address, so that the browser of the user connects
    // to this computer and the website can read the response (DNS rebinding). The Host header then contains the domain
    // name. Therefore, a loopback address accepts only an IP address or localhost in the header.
    //
    // Other addresses accept any header, because Prometheus addresses a container by its name. A browser cannot connect
    // to a Unix socket.
    private static Task CheckHostAsync(HttpContext context, RequestDelegate next)
    {
        string host = context.Request.Host.Host;

        return host.Equals("localhost", StringComparison.OrdinalIgnoreCase) || IPAddress.TryParse(host, out _)
            ? next(context)
            : WriteAsync(context, ApiResponse.FromError(
                StatusCodes.Status403Forbidden,
                "the Host header of the request must contain an IP address or localhost, which prevents websites " +
                "from reading the metrics through a browser. Use the IP address in the URL"));
    }

    private ApiResponse DescribeUnknownEndpoint(HttpContext context)
    {
        string method = context.Request.Method;
        PathString path = context.Request.Path;

        if (context.Response.StatusCode == StatusCodes.Status405MethodNotAllowed)
        {
            return ApiResponse.FromError(
                StatusCodes.Status405MethodNotAllowed,
                $"{path} does not support the method {method}. Use {context.Response.Headers.Allow}");
        }

        string knownEndpoints = endpoints.Count == 1
            ? $"The only available endpoint is {endpoints[0]}"
            : $"The available endpoints are {Text.JoinWithAnd([.. endpoints.Select(endpoint => endpoint.ToString())])}";

        return ApiResponse.FromError(
            context.Response.StatusCode, $"unknown endpoint {method} {path}. {knownEndpoints}");
    }

    private async Task AnswerAsync(HttpContext context, ApiEndpoint endpoint)
    {
        ApiResponse response = await CreateResponseAsync(context, endpoint);

        if (response.AfterResponse is { } afterResponse)
        {
            context.Response.OnCompleted(() =>
            {
                afterResponse();
                return Task.CompletedTask;
            });
        }

        await WriteAsync(context, response);
    }

    // The client receives a readable message. The details of an unexpected error are written to the daemon log.
    private async Task<ApiResponse> CreateResponseAsync(HttpContext context, ApiEndpoint endpoint)
    {
        const string Restarting =
            "the recorder is stopping, or it is restarting its services after an internal error. " +
            "Try again in a few seconds";

        try
        {
            if (await opened.Task)
            {
                Task<ApiResponse> handling = endpoint.Handle(await ReadBodyAsync(context));
                await Task.WhenAny(handling, stopping.Task);

                if (handling.IsCompleted)
                {
                    return await handling;
                }
            }

            return ApiResponse.FromError(StatusCodes.Status503ServiceUnavailable, Restarting);
        }
        catch (RequestRefusedException refusal)
        {
            return ApiResponse.FromError(refusal.Status, refusal.Message);
        }
        catch (Exception error)
            when (error is ServiceNotRunningException or ServiceEndedException { InnerException: null })
        {
            return ApiResponse.FromError(StatusCodes.Status503ServiceUnavailable, Restarting);
        }
        catch (TimeoutException)
        {
            return ApiResponse.FromError(
                StatusCodes.Status503ServiceUnavailable,
                "the recorder did not respond in time, for example because it is still loading a changed " +
                "configuration. Try again in a minute");
        }
        catch (Exception error)
        {
            logger.LogError(
                error,
                "The recorder could not respond to the request {Endpoint} because of an internal error.",
                endpoint);

            return ApiResponse.FromError(
                StatusCodes.Status500InternalServerError,
                "the recorder could not respond because of an internal error, whose details are in the recorder log");
        }
    }

    private static async Task<byte[]> ReadBodyAsync(HttpContext context)
    {
        using var limit = CancellationTokenSource.CreateLinkedTokenSource(context.RequestAborted);
        limit.CancelAfter(ReadTimeout);
        using var body = new MemoryStream();

        try
        {
            await context.Request.Body.CopyToAsync(body, limit.Token);
            return body.ToArray();
        }
        catch (Microsoft.AspNetCore.Http.BadHttpRequestException error)
            when (error.StatusCode == StatusCodes.Status413PayloadTooLarge)
        {
            throw new RequestRefusedException(
                error.StatusCode, $"the request body is larger than {MaximumBodyBytes} bytes");
        }
        catch (OperationCanceledException)
        {
            throw new RequestRefusedException(
                StatusCodes.Status408RequestTimeout,
                $"the recorder did not receive the complete request within {ReadTimeout.TotalSeconds} s");
        }
        catch (IOException error)
        {
            throw new RequestRefusedException(
                StatusCodes.Status400BadRequest,
                $"the recorder could not read the request: {Text.DescribeError(error)}");
        }
    }

    // Without a Content-Length header, Kestrel would send the body in chunks, which simple clients cannot read.
    private static async Task WriteAsync(HttpContext context, ApiResponse response)
    {
        context.Response.StatusCode = response.Status;
        context.Response.ContentType = response.ContentType;
        context.Response.ContentLength = response.Body.Length;
        context.Response.Headers.Connection = "close";
        await context.Response.Body.WriteAsync(response.Body);
    }

    private sealed class SupervisedLifetime : IHostLifetime
    {
        public Task WaitForStartAsync(CancellationToken cancellationToken)
        {
            return Task.CompletedTask;
        }

        public Task StopAsync(CancellationToken cancellationToken)
        {
            return Task.CompletedTask;
        }
    }
}
