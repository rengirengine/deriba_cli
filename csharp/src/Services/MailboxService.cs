using System.Threading.Channels;

namespace Deribad.Services;

/// <summary>
/// A service that handles one message at a time in the order of arrival. Its fields therefore need no locks. An
/// exception in a handler ends the service, because its state may be wrong. The supervisor then restarts it.
///
/// When the service is stopped, it first handles the messages that it has already received.
/// </summary>
internal abstract class MailboxService : Service
{
    private Run? currentRun;

    /// <summary>
    /// One run of the service, from a start until the stop or a crash. <see cref="Ended"/> receives the error that
    /// ended the run, or null after a stop.
    /// </summary>
    private sealed class Run
    {
        public Channel<Func<Task>> Messages { get; } =
            Channel.CreateUnbounded<Func<Task>>(new UnboundedChannelOptions { SingleReader = true });

        public TaskCompletionSource<Exception?> Ended { get; } =
            new(TaskCreationOptions.RunContinuationsAsynchronously);
    }

    public bool IsRunning => currentRun is { Ended.Task.IsCompleted: false };

    /// <summary>
    /// Starts the service. Other services can already send messages while <see cref="InitializeAsync"/> runs. The
    /// messages are handled afterwards.
    /// </summary>
    public sealed override async Task StartAsync(CancellationToken cancellationToken)
    {
        var run = new Run();
        currentRun = run;

        try
        {
            await InitializeAsync(cancellationToken);
            await base.StartAsync(cancellationToken);
        }
        catch (Exception error)
        {
            // Without this, a call that arrived during the start would wait forever.
            End(run, error);
            throw;
        }
    }

    public sealed override async Task StopAsync(CancellationToken cancellationToken)
    {
        currentRun?.Messages.Writer.TryComplete();

        try
        {
            await (ExecuteTask ?? Task.CompletedTask).WaitAsync(cancellationToken);
        }
        catch (Exception)
        {
            // The service crashed, or it did not stop in time. The supervisor checks this.
        }

        // This cancels a handler that is still running.
        await base.StopAsync(new CancellationToken(canceled: true));
    }

    protected sealed override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        Run run = currentRun!;
        Exception? failure = null;

        try
        {
            await foreach (Func<Task> handleMessage in run.Messages.Reader.ReadAllAsync(stoppingToken))
            {
                await handleMessage();
            }
        }
        catch (Exception error)
        {
            failure = error;
            throw;
        }
        finally
        {
            run.Messages.Writer.TryComplete();

            try
            {
                await TerminateAsync();
            }
            finally
            {
                End(run, failure);
            }
        }
    }

    /// <summary>Resets the state for a new run. The daemon does not start if this method fails.</summary>
    protected virtual Task InitializeAsync(CancellationToken cancellationToken)
    {
        return Task.CompletedTask;
    }

    /// <summary>Runs after the last message, also after a crash.</summary>
    protected virtual Task TerminateAsync()
    {
        return Task.CompletedTask;
    }

    /// <summary>
    /// Sends a message without waiting for it. It is discarded if the service is not running.
    /// </summary>
    protected void Send(Func<Task> handleMessage)
    {
        currentRun?.Messages.Writer.TryWrite(handleMessage);
    }

    /// <summary>
    /// Sends a message and waits for the result of its handler. Throws a <see cref="ServiceNotRunningException"/>
    /// if the service is not running, and a <see cref="ServiceEndedException"/> if it ends before it answers.
    /// </summary>
    protected Task<T> CallAsync<T>(Func<Task<T>> handleCall)
    {
        return CallAsync<T>(async answer => answer.TrySetResult(await handleCall()));
    }

    /// <summary>
    /// Sends a message and waits for its answer. The handler can return before it answers, so that the service
    /// handles other messages in the meantime.
    /// </summary>
    protected async Task<T> CallAsync<T>(Func<TaskCompletionSource<T>, Task> handleCall)
    {
        var answer = new TaskCompletionSource<T>(TaskCreationOptions.RunContinuationsAsynchronously);
        Run? run = currentRun;

        if (run is null || !run.Messages.Writer.TryWrite(() => handleCall(answer)))
        {
            throw new ServiceNotRunningException(GetType().Name);
        }

        await Task.WhenAny(answer.Task, run.Ended.Task);

        return answer.Task.IsCompleted
            ? await answer.Task
            : throw new ServiceEndedException(GetType().Name, await run.Ended.Task);
    }

    private static void End(Run run, Exception? failure)
    {
        run.Messages.Writer.TryComplete();
        run.Ended.TrySetResult(failure);
    }
}
