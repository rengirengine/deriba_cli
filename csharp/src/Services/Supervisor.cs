namespace Deribad.Services;

/// <summary>
/// Starts the services in the order of the list and stops them in the reverse order.
///
/// After a crash, the failed service and all services that started after it are restarted, because they depend on
/// it. The earlier services continue to run and keep their state. After more than three crashes within five seconds,
/// a restart does not solve the problem, and the daemon stops.
///
/// An exit of the Go worker is not a crash, because <see cref="Worker"/> starts a new one. The API therefore remains
/// available without a worker.
/// </summary>
internal sealed class Supervisor(IReadOnlyList<Service> services, ILogger logger)
{
    private const int MaximumRestarts = 3;
    private const long RestartPeriodMilliseconds = 5_000;

    // The crash of a service can end others that wait for its answer. Within this time, all of them have ended, and
    // the supervisor finds the first one in the list, which caused the crash.
    private static readonly TimeSpan CrashCollectionTime = TimeSpan.FromMilliseconds(20);

    private readonly Queue<long> restartTimes = new();

    /// <summary>
    /// Starts all services. If one of them fails, the method stops the others and throws the error of the failed
    /// one. A <see cref="StartRefusedException"/> already explains the reason to the user.
    /// </summary>
    public async Task StartAsync(CancellationToken cancellationToken)
    {
        for (int index = 0; index < services.Count; index++)
        {
            try
            {
                await services[index].StartAsync(cancellationToken);
            }
            catch (Exception error)
            {
                await StopAsync(index - 1);

                if (error is StartRefusedException or OperationCanceledException)
                {
                    throw;
                }

                throw new InvalidOperationException($"the service {NameOf(index)} could not start", error);
            }
        }
    }

    /// <summary>
    /// Restarts services after crashes until <paramref name="stopRequested"/> is cancelled. Returns true if a stop
    /// was requested, and false if the services crash repeatedly. The caller must then call
    /// <see cref="StopAsync()"/>.
    /// </summary>
    public async Task<bool> RunAsync(CancellationToken stopRequested)
    {
        var stop = new TaskCompletionSource();
        using CancellationTokenRegistration registration = stopRequested.Register(stop.SetResult);

        while (true)
        {
            await Task.WhenAny([stop.Task, .. services.Select(service => service.ExecuteTask!)]);

            if (stopRequested.IsCancellationRequested)
            {
                return true;
            }

            await Task.Delay(CrashCollectionTime, CancellationToken.None);

            if (!await RestartAsync(stopRequested))
            {
                return stopRequested.IsCancellationRequested;
            }
        }
    }

    /// <summary>Stops all services in the reverse order.</summary>
    public Task StopAsync()
    {
        return StopAsync(services.Count - 1);
    }

    // Restarts the services after a crash. Returns false if the daemon must stop.
    private async Task<bool> RestartAsync(CancellationToken stopRequested)
    {
        // The services before this index have been started. The others are stopped.
        int startedCount = services.Count;

        while (true)
        {
            // A service can also crash while later ones are started again.
            int failedIndex = services.Take(startedCount).ToList().FindIndex(service => service.ExecuteTask!.IsCompleted);

            if (failedIndex >= 0)
            {
                Exception? error = services[failedIndex].ExecuteTask!.Exception?.InnerException;
                logger.LogError(
                    error, "The service {Service} ended because of an internal error.", NameOf(failedIndex));

                for (int index = startedCount - 1; index > failedIndex; index--)
                {
                    if (!await StopServiceAsync(services[index]))
                    {
                        return false;
                    }
                }

                startedCount = failedIndex;
            }

            if (startedCount == services.Count)
            {
                return true;
            }

            // A failed start counts as another crash.
            if (!IsRestartPermitted() || stopRequested.IsCancellationRequested)
            {
                return false;
            }

            try
            {
                while (startedCount < services.Count)
                {
                    await services[startedCount].StartAsync(stopRequested);
                    startedCount++;
                }
            }
            catch (OperationCanceledException) when (stopRequested.IsCancellationRequested)
            {
                return false;
            }
            catch (Exception startError)
            {
                logger.LogError(
                    startError, "The recorder could not start the service {Service} again.", NameOf(startedCount));

                // The crash of an earlier service can be the reason.
                await Task.Delay(CrashCollectionTime, CancellationToken.None);
            }
        }
    }

    // Counts a restart and returns false if there were too many.
    private bool IsRestartPermitted()
    {
        long now = Clock.MonotonicMilliseconds;
        restartTimes.Enqueue(now);

        while (now - restartTimes.Peek() > RestartPeriodMilliseconds)
        {
            restartTimes.Dequeue();
        }

        return restartTimes.Count <= MaximumRestarts;
    }

    private async Task StopAsync(int lastIndex)
    {
        for (int index = lastIndex; index >= 0; index--)
        {
            await StopServiceAsync(services[index]);
        }
    }

    // Returns whether the service has ended.
    private async Task<bool> StopServiceAsync(Service service)
    {
        using var limit = new CancellationTokenSource(service.StopLimit);

        try
        {
            await service.StopAsync(limit.Token).WaitAsync(limit.Token);
        }
        catch (Exception error) when (error is not OperationCanceledException)
        {
            logger.LogError(
                error,
                "The recorder encountered an internal error while stopping the service {Service}.",
                service.GetType().Name);
        }
        catch (OperationCanceledException)
        {
            // The check below reports a service that is still running.
        }

        if (service.ExecuteTask is { IsCompleted: false })
        {
            logger.LogError(
                "The service {Service} did not stop within {Seconds} s.",
                service.GetType().Name,
                service.StopLimit.TotalSeconds);

            return false;
        }

        return true;
    }

    private string NameOf(int index)
    {
        return services[index].GetType().Name;
    }
}
