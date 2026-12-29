using Microsoft.Extensions.Hosting;

namespace Deribad.Services;

/// <summary>
/// A part of the daemon that the <see cref="Supervisor"/> starts, stops and restarts after a crash.
///
/// The same object is started again after a crash. <see cref="BackgroundService.StartAsync"/> of each service
/// must therefore reset the state that belongs to one run. A field that it does not reset survives the crash.
/// </summary>
internal abstract class Service : BackgroundService
{
    /// <summary>
    /// The time in which the service must stop. The service is abandoned afterwards, so that a blocked part cannot
    /// prevent the stop of the daemon.
    /// </summary>
    public virtual TimeSpan StopLimit => TimeSpan.FromSeconds(5);

    /// <summary>
    /// Starts the service. The token cancels only the start. <see cref="BackgroundService"/> would also use it to stop
    /// the service, and a stop request would then stop all services at once instead of in their order.
    /// </summary>
    public override Task StartAsync(CancellationToken cancellationToken)
    {
        cancellationToken.ThrowIfCancellationRequested();
        return base.StartAsync(CancellationToken.None);
    }

    /// <summary>Waits until the service is stopped.</summary>
    protected static Task WaitForStopAsync(CancellationToken stopping)
    {
        return Task.Delay(Timeout.InfiniteTimeSpan, stopping);
    }
}

/// <summary>The service was not running, so it did not receive the call.</summary>
internal sealed class ServiceNotRunningException(string service)
    : Exception($"{service} is not running");

/// <summary>
/// The service ended before it responded to the call. <see cref="Exception.InnerException"/> is the error that ended
/// it, or null if it was stopped.
/// </summary>
internal sealed class ServiceEndedException(string service, Exception? cause)
    : Exception($"{service} ended before it responded", cause);
