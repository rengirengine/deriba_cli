using System.Buffers.Binary;
using System.ComponentModel;
using System.Diagnostics.CodeAnalysis;
using System.Text.Json;
using System.Threading.Channels;
using Deribad.Protocol;
using Deribad.Services;

namespace Deribad.Programs;

/// <summary>
/// A running Go worker (<c>deriba worker</c>) and the messages that the daemon exchanges with it
/// (wiki/developers/protocol.md). Requests and responses are JSON documents with a prefix of 4 bytes that contains the
/// length in big-endian order. The daemon can send further requests before the worker has responded to earlier ones.
///
/// A worker that is blocked does not read its requests. They are queued without a limit, so that sending never blocks
/// the daemon, which can still replace the worker.
/// </summary>
[SuppressMessage("Design", "CA1001", Justification = "ObserveAsync disposes the fields after the worker has exited.")]
internal sealed class WorkerConnection
{
    // The worker exits if a request is longer.
    private const int MaximumRequestBytes = 64 * 1024 * 1024;

    // A longer response can only be the result of a damaged connection, for example because the worker wrote other text
    // to its standard output.
    private const int MaximumResponseBytes = 512 * 1024 * 1024;

    private const int LengthBytes = sizeof(uint);

    // After the exit of the worker, its remaining responses are read for at most this time. A program that the worker
    // started can keep the pipe open.
    private static readonly TimeSpan RemainingResponsesTime = TimeSpan.FromMilliseconds(100);

    private readonly ChildProcess process;
    private readonly ILogger logger;
    private readonly Lock gate = new();
    private readonly Dictionary<long, TaskCompletionSource<WorkerResponse>> pendingRequests = [];
    private readonly Channel<byte[]> queuedMessages = Channel.CreateUnbounded<byte[]>();
    private readonly CancellationTokenSource connectionEnded = new();
    private readonly TaskCompletionSource<WorkerFailure> failed =
        new(TaskCreationOptions.RunContinuationsAsynchronously);

    private readonly TaskCompletionSource ended = new(TaskCreationOptions.RunContinuationsAsynchronously);

    private long lastRequestId;
    private WorkerException? endError;

    private WorkerConnection(ChildProcess process, ILogger logger)
    {
        this.process = process;
        this.logger = logger;
        ProcessId = process.Id;
    }

    public int ProcessId { get; }

    /// <summary>
    /// Completes with the reason why the worker must be replaced: its exit, or the first call of <see cref="Fail"/>.
    /// </summary>
    public Task<WorkerFailure> Failed => failed.Task;

    /// <summary>
    /// Starts the <c>deriba</c> executable at <paramref name="program"/> as the worker. Throws a
    /// <see cref="WorkerException"/> if this is impossible.
    /// </summary>
    public static WorkerConnection Start(string program, ILogger logger)
    {
        if (!File.Exists(program))
        {
            throw new WorkerException(
                WorkerException.Unavailable,
                $"the program {program} does not exist " +
                "(`deriba start` sets this path in the environment variable DERIBA_WORKER_PROGRAM)");
        }

        try
        {
            var connection = new WorkerConnection(ChildProcess.Start(program, ["worker"]), logger);
            _ = connection.WriteRequestsAsync();
            _ = connection.ObserveAsync();
            return connection;
        }
        catch (Win32Exception error)
        {
            throw new WorkerException(
                WorkerException.Unavailable, $"the program {program} cannot start: {Text.DescribeError(error)}");
        }
    }

    /// <summary>
    /// Sends a request and returns the result of the response. Throws a <see cref="WorkerException"/> if the worker
    /// returned an error or has ended, and a <see cref="TimeoutException"/> if it does not respond in time.
    /// </summary>
    public async Task<JsonElement> RequestAsync(string operation, JsonElement arguments, TimeSpan timeout)
    {
        long requestId = Interlocked.Increment(ref lastRequestId);
        var request = new WorkerRequest { RequestId = requestId, Operation = operation, Arguments = arguments };
        byte[] message = Encode(request);
        var pending = new TaskCompletionSource<WorkerResponse>(TaskCreationOptions.RunContinuationsAsynchronously);

        lock (gate)
        {
            if (endError is not null)
            {
                throw endError;
            }

            pendingRequests.Add(requestId, pending);
        }

        queuedMessages.Writer.TryWrite(message);
        WorkerResponse response;

        try
        {
            response = await pending.Task.WaitAsync(timeout);
        }
        finally
        {
            lock (gate)
            {
                pendingRequests.Remove(requestId);
            }
        }

        if (!response.Succeeded)
        {
            throw response.Error is { } error
                ? new WorkerException(error.Kind, error.Message)
                : new WorkerException(
                    WorkerException.MalformedResult,
                    $"the process that sends the pings rejected the request {operation} without a reason");
        }

        return response.Result ?? default;
    }

    /// <summary>
    /// Reports a worker that is running but not functioning. The method has no effect after the first failure.
    /// </summary>
    public void Fail(WorkerFailure failure)
    {
        failed.TrySetResult(failure);
    }

    /// <summary>
    /// Kills the worker and the programs that it started. All pending and later requests receive the error. This method
    /// must be called for each connection.
    /// </summary>
    public void End(WorkerException error)
    {
        TaskCompletionSource<WorkerResponse>[] unanswered;

        lock (gate)
        {
            endError ??= error;
            unanswered = [.. pendingRequests.Values];
        }

        process.Kill();
        connectionEnded.Cancel();
        queuedMessages.Writer.TryComplete();

        foreach (TaskCompletionSource<WorkerResponse> pending in unanswered)
        {
            pending.TrySetException(error);
        }

        ended.TrySetResult();
    }

    private static byte[] Encode(WorkerRequest request)
    {
        byte[] json = JsonSerializer.SerializeToUtf8Bytes(request, Json.Types.WorkerRequest);

        if (json.Length > MaximumRequestBytes)
        {
            throw new WorkerException(
                WorkerException.RequestTooLarge,
                $"the request {request.Operation} has {json.Length} bytes, although the process that sends the pings " +
                $"accepts at most {MaximumRequestBytes} bytes");
        }

        byte[] message = new byte[LengthBytes + json.Length];
        BinaryPrimitives.WriteUInt32BigEndian(message, (uint)json.Length);
        json.CopyTo(message, LengthBytes);
        return message;
    }

    private async Task WriteRequestsAsync()
    {
        Stream input = process.Input;

        try
        {
            await foreach (byte[] message in queuedMessages.Reader.ReadAllAsync(connectionEnded.Token))
            {
                await input.WriteAsync(message, connectionEnded.Token);
                await input.FlushAsync(connectionEnded.Token);
            }
        }
        catch (Exception error) when (error is IOException or OperationCanceledException or ObjectDisposedException)
        {
            // The worker has exited, which ObserveAsync reports.
        }
    }

    // Reads the responses until the worker exits, and then reports the exit.
    private async Task ObserveAsync()
    {
        Task readResponses = ReadResponsesAsync(process.Output);
        int exitStatus = await process.ExitStatus;
        connectionEnded.CancelAfter(RemainingResponsesTime);
        await readResponses;

        Fail(new WorkerFailure(
            WorkerFailureReason.Exited,
            $"the process that sends the pings ended unexpectedly with the exit status {exitStatus} " +
            "(the recorder log may contain its output)",
            exitStatus));

        await ended.Task;
        process.Dispose();
        connectionEnded.Dispose();
    }

    private async Task ReadResponsesAsync(Stream output)
    {
        byte[] lengthPrefix = new byte[LengthBytes];

        try
        {
            while (true)
            {
                await output.ReadExactlyAsync(lengthPrefix, connectionEnded.Token);
                uint length = BinaryPrimitives.ReadUInt32BigEndian(lengthPrefix);

                if (length > MaximumResponseBytes)
                {
                    Fail(new WorkerFailure(
                        WorkerFailureReason.AnsweredWithErrors,
                        "the process that sends the pings returned a response with the impossible length of " +
                        $"{length} bytes"));

                    return;
                }

                byte[] json = new byte[length];
                await output.ReadExactlyAsync(json, connectionEnded.Token);
                Receive(json);
            }
        }
        catch (Exception error) when (error is IOException or OperationCanceledException or ObjectDisposedException)
        {
            // The worker has exited or was killed.
        }
    }

    // A response to a request that has already timed out is ignored.
    private void Receive(byte[] json)
    {
        WorkerResponse? response = null;
        string problem = "null";

        try
        {
            response = JsonSerializer.Deserialize(json, Json.Types.WorkerResponse);
        }
        catch (JsonException error)
        {
            problem = error.Message;
        }

        if (response is null)
        {
            logger.LogError("The process that sends the pings returned an unreadable response: {Problem}", problem);
            return;
        }

        lock (gate)
        {
            if (pendingRequests.TryGetValue(response.RequestId, out TaskCompletionSource<WorkerResponse>? pending))
            {
                pending.TrySetResult(response);
            }
        }
    }
}
