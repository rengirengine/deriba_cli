using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization.Metadata;
using Deribad.Events;
using Deribad.Programs;
using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Runs the Go worker, which measures the targets, stores the results and evaluates the alerts. The service forwards
/// the requests of other services to the worker (see <see cref="WorkerRequests"/>).
///
/// The service starts another worker if the current one exits, does not respond or cannot start (see
/// <see cref="WorkerFailures"/>). The first worker of a daemon is an exception. If it fails, the daemon does not start
/// (see <see cref="WaitForConfigurationAsync"/>).
///
/// A replacement worker receives the contents of the configuration files that were loaded last, and does not read the
/// files on the disk. As a result, only <see cref="ReloadAsync"/> and a restart of the daemon change the
/// configuration. The description of the worker and the configuration survive a crash of the service.
/// </summary>
internal sealed class Worker(
    string program, LoadArguments loadArguments, Func<RecorderEvent, Task> recordEvent, ILogger logger) : Service
{
    private const string NotLoadedYet = "the process that sends the pings has not loaded the configuration yet";
    private const string RecorderIsStopping = "the recorder is stopping";

    // The time limit of the first worker for the requests worker.describe and configuration.load together. It must be
    // shorter than the 20 seconds after which `deriba start` kills a daemon that does not respond. Otherwise, the
    // blocked worker would continue to run.
    private static readonly TimeSpan FirstLoadTimeout = TimeSpan.FromSeconds(15);

    // This must be shorter than the 15 seconds in which `deriba stop` expects the daemon to exit.
    private static readonly TimeSpan StopTimeout = TimeSpan.FromSeconds(3);

    // Protects all following fields.
    private readonly Lock gate = new();

    // These fields survive a crash of the service.
    private WorkerDescription? description;
    private LoadedConfiguration? configuration;

    // The worker is null while none is running. The problem is null only while the worker is measuring.
    private WorkerConnection? current;
    private string? problem = NotLoadedYet;
    private WorkerConnection? reloading;
    private bool firstWorkerFailed;
    private long? stopDeadlineMilliseconds;
    private TaskCompletionSource changed = new(TaskCreationOptions.RunContinuationsAsynchronously);

    /// <summary>The time limit for each request of a load. Tests shorten it.</summary>
    public TimeSpan LoadTimeout { get; init; } = TimeSpan.FromSeconds(30);

    /// <summary>The first pause between two workers. Tests shorten it.</summary>
    public TimeSpan FirstPause { get; init; } = WorkerFailures.DefaultFirstPause;

    /// <summary>The reason why the daemon is not currently measuring, as the end of a sentence, or null.</summary>
    public string? Problem
    {
        get
        {
            lock (gate)
            {
                return problem;
            }
        }
    }

    /// <summary>The result of <c>worker.describe</c> of the current or the previous worker.</summary>
    public WorkerDescription? Description
    {
        get
        {
            lock (gate)
            {
                return description;
            }
        }
    }

    /// <summary>The process ID of the current worker, or null.</summary>
    public int? ProcessId
    {
        get
        {
            lock (gate)
            {
                return current?.ProcessId;
            }
        }
    }

    public override Task StartAsync(CancellationToken cancellationToken)
    {
        lock (gate)
        {
            current = null;
            problem = NotLoadedYet;
            reloading = null;
            firstWorkerFailed = false;
            stopDeadlineMilliseconds = null;
        }

        return base.StartAsync(cancellationToken);
    }

    /// <summary>
    /// Waits until the first worker of the daemon has loaded the configuration. Throws a
    /// <see cref="WorkerException"/> if this worker fails, because it is not replaced. If a configuration was loaded
    /// before, the method returns it immediately, even if no worker is running. During a reload, the method waits for
    /// its end, because the worker may already use the new configuration. Throws a <see cref="TimeoutException"/> after
    /// the given time.
    /// </summary>
    public async Task<LoadedConfiguration> WaitForConfigurationAsync(TimeSpan timeout, CancellationToken cancellation)
    {
        while (true)
        {
            Task nextChange;

            lock (gate)
            {
                bool isReloading = reloading is not null && reloading == current;

                if (!isReloading && configuration is not null)
                {
                    return configuration;
                }

                if (firstWorkerFailed)
                {
                    throw Unavailable();
                }

                if (ExecuteTask is { IsCompleted: true })
                {
                    throw new ServiceEndedException(nameof(Worker), ExecuteTask.Exception?.InnerException);
                }

                nextChange = changed.Task;
            }

            await nextChange.WaitAsync(timeout, cancellation);
        }
    }

    /// <summary>
    /// Sends a request to the worker and decodes the result. Throws a <see cref="WorkerException"/> if the worker is
    /// not measuring, returns an error or does not respond in time.
    /// </summary>
    public async Task<TResult> RequestAsync<TArguments, TResult>(
        string operation,
        TArguments arguments,
        JsonTypeInfo<TArguments> argumentsType,
        JsonTypeInfo<TResult> resultType,
        TimeSpan timeout)
    {
        WorkerConnection worker;

        lock (gate)
        {
            worker = problem is null ? current! : throw Unavailable();
        }

        JsonElement json = JsonSerializer.SerializeToElement(arguments, argumentsType);

        try
        {
            return Decode(operation, await worker.RequestAsync(operation, json, timeout), resultType);
        }
        catch (TimeoutException)
        {
            throw DidNotAnswer(operation, timeout);
        }
    }

    /// <summary>
    /// Reloads the configuration file. Throws a <see cref="WorkerException"/> if this fails. The worker then keeps the
    /// previous configuration. A worker that does not respond is replaced.
    /// </summary>
    public async Task<LoadedConfiguration> ReloadAsync()
    {
        const string Operation = "configuration.load";
        WorkerConnection worker;

        lock (gate)
        {
            worker = problem is null ? current! : throw Unavailable();
            reloading = worker;
        }

        try
        {
            JsonElement result;

            try
            {
                result = await worker.RequestAsync(Operation, Serialize(loadArguments), LoadTimeout);
            }
            catch (TimeoutException)
            {
                WorkerException error = DidNotAnswer(Operation, LoadTimeout);
                worker.Fail(new WorkerFailure(WorkerFailureReason.DidNotAnswer, error.Message));
                throw error;
            }

            LoadedConfiguration loaded;

            try
            {
                loaded = Decode(Operation, result, Json.Types.LoadedConfiguration);
            }
            catch (WorkerException error)
            {
                // The worker already uses the new configuration, but the daemon could not decode it.
                worker.Fail(new WorkerFailure(WorkerFailureReason.AnsweredWithErrors, error.Message));
                throw;
            }

            lock (gate)
            {
                configuration = loaded;
            }

            return loaded;
        }
        finally
        {
            lock (gate)
            {
                if (reloading == worker)
                {
                    reloading = null;
                }
            }

            ReportChange();
        }
    }

    /// <summary>
    /// Replaces a worker that is running but not functioning (see <see cref="WorkerWatch"/>). The method has no effect
    /// if no worker is currently measuring.
    /// </summary>
    public void Replace(WorkerFailure failure)
    {
        lock (gate)
        {
            if (problem is null)
            {
                current?.Fail(failure);
            }
        }
    }

    /// <summary>
    /// Informs the service that the daemon is stopping. The worker then has 3 seconds to respond to pending requests
    /// and to complete its measurement. This limit prevents a blocked worker from delaying the stop of the other
    /// services.
    /// </summary>
    public void PrepareToStop()
    {
        lock (gate)
        {
            stopDeadlineMilliseconds = Clock.MonotonicMilliseconds + (long)StopTimeout.TotalMilliseconds;
        }

        _ = EndWorkerAtDeadlineAsync();
    }

    public override async Task StopAsync(CancellationToken cancellationToken)
    {
        WorkerConnection? worker;
        bool isMeasuring;
        TimeSpan remainingTime;

        lock (gate)
        {
            worker = current;
            isMeasuring = problem is null;
            long now = Clock.MonotonicMilliseconds;
            stopDeadlineMilliseconds ??= now + (long)StopTimeout.TotalMilliseconds;
            remainingTime = TimeSpan.FromMilliseconds(Math.Max(stopDeadlineMilliseconds.Value - now, 0));
        }

        // A worker that has not started to measure has no results to save. It may be waiting several seconds for the
        // lock of the data directory.
        if (worker is not null && isMeasuring)
        {
            try
            {
                // The worker responds after it has written all results to the disk, and can then be killed. If only its
                // standard input were closed, it would log an error, because it could not send its response to the
                // pending sampling.next request.
                await worker.RequestAsync("sampling.stop", Serialize(new NoArguments()), remainingTime);
            }
            catch (Exception error) when (error is WorkerException or TimeoutException)
            {
                // The worker is killed in any case.
            }
        }

        worker?.Fail(new WorkerFailure(WorkerFailureReason.Exited, RecorderIsStopping));
        await base.StopAsync(cancellationToken);
    }

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        try
        {
            await RunWorkersAsync(stoppingToken);
        }
        finally
        {
            WorkerConnection? remaining;

            lock (gate)
            {
                remaining = current;
                current = null;
                problem = "the recorder is stopping or restarting its services";
            }

            // After a crash of this service, the worker would otherwise keep the lock of the data directory, and the
            // next one could not start.
            remaining?.End(Unavailable());
        }
    }

    private async Task RunWorkersAsync(CancellationToken stoppingToken)
    {
        var failures = new WorkerFailures(FirstPause);

        while (true)
        {
            long startedAt = Clock.MonotonicMilliseconds;
            WorkerFailure failure = await RunWorkerAsync(startedAt);
            var runningTime = TimeSpan.FromMilliseconds(Clock.MonotonicMilliseconds - startedAt);
            bool isReplaced;

            lock (gate)
            {
                isReplaced = configuration is not null && stopDeadlineMilliseconds is null;
            }

            if (!isReplaced)
            {
                await WaitForStopAsync(stoppingToken);
            }

            (TimeSpan pause, bool isNew) = failures.Add(failure.Problem, runningTime);
            await ReportProblemAsync(failure, isNew);
            await Task.Delay(pause, stoppingToken);
        }
    }

    // Starts a worker and returns the reason of its end.
    private async Task<WorkerFailure> RunWorkerAsync(long startedAtMilliseconds)
    {
        WorkerFailure failure;
        WorkerConnection? worker = null;

        try
        {
            worker = WorkerConnection.Start(program, logger);
            bool isStopping;

            lock (gate)
            {
                current = worker;
                isStopping = stopDeadlineMilliseconds is not null;
            }

            if (isStopping)
            {
                // StopAsync may not have found this worker.
                worker.Fail(new WorkerFailure(WorkerFailureReason.Exited, RecorderIsStopping));
            }

            _ = LoadConfigurationAsync(worker, startedAtMilliseconds);
            failure = await worker.Failed;
        }
        catch (WorkerException error)
        {
            failure = new WorkerFailure(WorkerFailureReason.DidNotStart, error.Message);
        }

        WorkerException endError;

        lock (gate)
        {
            current = null;
            firstWorkerFailed = configuration is null;
            // The daemon reports the failure of the first worker as the reason why it does not start.
            problem = firstWorkerFailed ? failure.ErrorMessage : failure.Problem;
            endError = Unavailable();
        }

        worker?.End(endError);
        ReportChange();
        return failure;
    }

    private async Task LoadConfigurationAsync(WorkerConnection worker, long startedAtMilliseconds)
    {
        LoadedConfiguration? kept;

        lock (gate)
        {
            kept = configuration;
        }

        try
        {
            WorkerDescription loadedDescription = await RequestForLoadAsync(
                "worker.describe", Serialize(new NoArguments()), Json.Types.WorkerDescription);

            lock (gate)
            {
                description = loadedDescription;
            }

            LoadedConfiguration loaded = await RequestForLoadAsync(
                "configuration.load",
                Serialize(loadArguments with { Files = kept?.Files }),
                Json.Types.LoadedConfiguration);

            lock (gate)
            {
                if (current != worker)
                {
                    return;
                }

                configuration = loaded;
                problem = null;
            }

            ReportChange();
        }
        catch (WorkerException error)
        {
            WorkerFailureReason reason = error.Kind == WorkerException.DidNotAnswer
                ? WorkerFailureReason.DidNotAnswer
                : WorkerFailureReason.DidNotStart;

            // This has no effect if the worker has already ended.
            worker.Fail(new WorkerFailure(reason, error.Message));
        }

        async Task<TResult> RequestForLoadAsync<TResult>(
            string operation, JsonElement arguments, JsonTypeInfo<TResult> resultType)
        {
            TimeSpan timeout = LoadTimeout;
            TimeSpan remainingTime = timeout;

            if (kept is null)
            {
                timeout = LoadTimeout < FirstLoadTimeout ? LoadTimeout : FirstLoadTimeout;
                var runningTime = TimeSpan.FromMilliseconds(Clock.MonotonicMilliseconds - startedAtMilliseconds);
                remainingTime = runningTime < timeout ? timeout - runningTime : TimeSpan.Zero;
            }

            try
            {
                return Decode(operation, await worker.RequestAsync(operation, arguments, remainingTime), resultType);
            }
            catch (TimeoutException)
            {
                throw DidNotAnswer(operation, timeout);
            }
        }
    }

    private async Task EndWorkerAtDeadlineAsync()
    {
        await Task.Delay(StopTimeout);

        lock (gate)
        {
            if (stopDeadlineMilliseconds is not null)
            {
                current?.Fail(new WorkerFailure(WorkerFailureReason.Exited, RecorderIsStopping));
            }
        }
    }

    // The event is recorded only for a new problem. Repeated problems are written to the daemon log.
    private async Task ReportProblemAsync(WorkerFailure failure, bool isNew)
    {
        string text = $"The recorder is not measuring at the moment, because {failure.Problem}.";

        if (!isNew)
        {
            logger.LogWarning("{Problem}", text);
            return;
        }

        var details = new JsonObject
        {
            ["reason"] = JsonNamingPolicy.SnakeCaseLower.ConvertName(failure.Reason.ToString()),
            ["exit_status"] = failure.ExitStatus,
            ["error_message"] = failure.ErrorMessage,
        };

        await recordEvent(
            new RecorderEvent("worker_exited", $"{text} The recorder starts this process again.", details));
    }

    // Informs the callers of WaitForConfigurationAsync.
    private void ReportChange()
    {
        TaskCompletionSource previous;

        lock (gate)
        {
            previous = changed;
            changed = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        }

        previous.SetResult();
    }

    // Returns the error for requests while no worker is measuring. The alerts ignore errors of the kind
    // "worker_stopping".
    private WorkerException Unavailable()
    {
        string kind = stopDeadlineMilliseconds is null ? WorkerException.Unavailable : WorkerException.Stopping;
        return new WorkerException(kind, problem!);
    }

    private static WorkerException DidNotAnswer(string operation, TimeSpan timeout)
    {
        return new WorkerException(
            WorkerException.DidNotAnswer,
            $"the process that sends the pings did not respond to the request {operation} within " +
            ExternalProgram.DescribeTimeout(timeout));
    }

    private static JsonElement Serialize(LoadArguments arguments)
    {
        return JsonSerializer.SerializeToElement(arguments, Json.Types.LoadArguments);
    }

    private static JsonElement Serialize(NoArguments arguments)
    {
        return JsonSerializer.SerializeToElement(arguments, Json.Types.NoArguments);
    }

    private static TResult Decode<TResult>(string operation, JsonElement result, JsonTypeInfo<TResult> resultType)
    {
        string problem = "the result is empty";

        try
        {
            if (result.ValueKind != JsonValueKind.Undefined && result.Deserialize(resultType) is { } decoded)
            {
                return decoded;
            }
        }
        catch (JsonException error)
        {
            problem = error.Message.TrimEnd('.');
        }

        throw new WorkerException(
            WorkerException.MalformedResult,
            $"the process that sends the pings returned an invalid result for the request {operation}: {problem}");
    }
}
