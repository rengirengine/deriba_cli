using System.ComponentModel;
using Deribad.Programs;

namespace Deribad.Services;

/// <summary>
/// Runs <c>deriba tend</c>, which makes the automatic repairs that the rules of the user allow. It is separate from the
/// worker, because a repair can take up to a minute and must not interrupt the measurements.
///
/// The service restarts the program after each exit, with the pauses of <see cref="WorkerFailures"/>. A failure is only
/// logged, because the daemon can measure without this program.
///
/// The program exits when its standard input is closed. If a repair is running, the program first restores the previous
/// settings. Therefore, this service never kills it.
/// </summary>
internal sealed class Repairs(string program, ILogger logger) : Service
{
    /// <summary>The first pause between two runs of the program. Tests shorten it.</summary>
    public TimeSpan FirstPause { get; init; } = WorkerFailures.DefaultFirstPause;

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        var failures = new WorkerFailures(FirstPause);

        while (true)
        {
            long startedAt = Clock.MonotonicMilliseconds;
            string problem = await RunProgramAsync(stoppingToken);
            var runningTime = TimeSpan.FromMilliseconds(Clock.MonotonicMilliseconds - startedAt);
            (TimeSpan pause, bool isNew) = failures.Add(problem, runningTime);

            if (isNew)
            {
                logger.LogWarning(
                    "Deriba cannot make automatic repairs at the moment, because {Problem}. " +
                    "The recorder starts this command again.",
                    problem);
            }

            await Task.Delay(pause, stoppingToken);
        }
    }

    // Returns the reason why the program ended.
    private async Task<string> RunProgramAsync(CancellationToken stoppingToken)
    {
        ChildProcess process;

        try
        {
            process = ChildProcess.Start(program, ["tend"]);
        }
        catch (Win32Exception error)
        {
            return $"the command `deriba tend` cannot start: {Text.DescribeError(error)}";
        }

        // The end of this block closes the standard input of the program, also when the service is stopped.
        using (process)
        using (var output = new StreamReader(process.Output))
        {
            while (await output.ReadLineAsync(stoppingToken) is { } line)
            {
                logger.LogInformation("deriba tend: {Line}", line.Trim());
            }

            return "the command `deriba tend` ended with the exit status " +
                $"{await process.ExitStatus.WaitAsync(stoppingToken)}";
        }
    }
}
