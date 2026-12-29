using Deribad.Protocol;

namespace Deribad.Services;

/// <summary>
/// Continuously requests the next records from the worker and passes them to the <see cref="Coordinator"/>. The worker
/// responds when a record is available, or after 30 seconds without one.
///
/// When the worker is replaced, the service continues after the last record that it received. The first request of a
/// new daemon returns only records since the start of its measurement, so records of the previous run are not repeated.
///
/// The service also replaces a worker that does not respond or has stopped measuring (see <see cref="WorkerWatch"/>).
/// </summary>
/// <param name="requestRecords">Returns the records after a number
/// (<see cref="WorkerRequests.NextRecordsAsync"/>).</param>
/// <param name="handleRecords">Applies the records (<see cref="Coordinator.HandleRecordsAsync"/>). It returns false if
/// the records must be requested again.</param>
/// <param name="replaceWorker">Replaces the worker (<see cref="Worker.Replace"/>).</param>
/// <param name="logger">The daemon log.</param>
internal sealed class RecordReader(
    Func<long?, Task<NextRecords>> requestRecords,
    Func<NextRecords, Task<bool>> handleRecords,
    Action<WorkerFailure> replaceWorker,
    ILogger logger) : Service
{
    /// <summary>The monotonic clock. Tests replace it.</summary>
    public Func<long> MonotonicMilliseconds { get; init; } = () => Clock.MonotonicMilliseconds;

    /// <summary>The time between an error and the next request. Tests shorten it.</summary>
    public TimeSpan PauseAfterError { get; init; } = TimeSpan.FromSeconds(1);

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        var watch = new WorkerWatch(MonotonicMilliseconds());
        long? lastRecordNumber = null;

        // The error that was logged since the latest successful response, or null.
        string? loggedError = null;

        while (true)
        {
            long requestedAt = MonotonicMilliseconds();
            NextRecords? nextRecords = null;
            WorkerException? error = null;

            try
            {
                nextRecords = await requestRecords(lastRecordNumber).WaitAsync(stoppingToken);
            }
            catch (WorkerException workerError)
            {
                error = workerError;
            }

            // The time is read before the records are handled, so that the watch measures only the response time of the
            // worker.
            long answeredAt = MonotonicMilliseconds();
            bool isPauseNeeded;

            if (nextRecords is null)
            {
                watch.AddError(error!, requestedAt, answeredAt);
                isPauseNeeded = true;

                // A persistent error occurs every second, so it is logged only once. The worker service already records
                // the reason if no worker is measuring.
                if (error!.Kind is not (WorkerException.Unavailable or WorkerException.Stopping)
                    && error.Message != loggedError)
                {
                    logger.LogError(
                        "The recorder did not receive the latest results of the pings: {Problem}.", error.Message);

                    loggedError = error.Message;
                }
            }
            else
            {
                watch.AddRecords(nextRecords, requestedAt, answeredAt);

                if (lastRecordNumber is not null && nextRecords.RecordsAreMissing)
                {
                    // The files no longer contain all records after the last one, for example because the user deleted
                    // them. The next request returns the records since the start of the measurement. This response is
                    // discarded, because it can contain earlier records.
                    lastRecordNumber = null;
                    isPauseNeeded = false;
                }
                else if (await TryHandleRecordsAsync(nextRecords, stoppingToken))
                {
                    lastRecordNumber = nextRecords.LastRecordNumber ?? lastRecordNumber;
                    loggedError = null;
                    isPauseNeeded = false;
                }
                else
                {
                    isPauseNeeded = true;
                }
            }

            if (isPauseNeeded)
            {
                await Task.Delay(PauseAfterError, stoppingToken);
            }

            if (watch.FindFailure(answeredAt) is { } failure)
            {
                replaceWorker(failure);
                watch.StartAgain(answeredAt);
            }
        }
    }

    // Returns false if the coordinator is not running yet or a reload is in progress, so that the same records are
    // requested again. They are not requested again after a crash of a service. The same records could cause the same
    // error repeatedly until the supervisor stops the daemon.
    private async Task<bool> TryHandleRecordsAsync(NextRecords nextRecords, CancellationToken stoppingToken)
    {
        try
        {
            return await handleRecords(nextRecords).WaitAsync(stoppingToken);
        }
        catch (ServiceNotRunningException)
        {
            return false;
        }
        catch (ServiceEndedException)
        {
            return true;
        }
    }
}
