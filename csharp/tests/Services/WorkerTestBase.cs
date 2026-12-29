using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

/// <summary>Runs <see cref="Worker"/> with the invented worker program.</summary>
public abstract class WorkerTestBase : DirectoryTest
{
    private readonly List<Worker> startedWorkers = [];

    private protected EventCollector Events { get; } = new();

    private protected TestLog Log { get; } = new();

    private protected InventedWorker Program => field ??= new InventedWorker(TestDirectory);

    [TestCleanup]
    public async Task StopWorkers()
    {
        foreach (Worker worker in startedWorkers.Where(worker => worker.ExecuteTask is { IsCompleted: false }))
        {
            // This waits for the end of the service. Otherwise the test host could exit while the service kills its
            // program, which would then stay suspended forever.
            await worker.StopAsync(CancellationToken.None);
        }
    }

    /// <summary>
    /// Starts the service. The first pause between two workers is one millisecond unless the test changes it.
    /// </summary>
    private protected async Task<Worker> StartAsync(
        string? program = null, int loadTimeoutMilliseconds = 30_000, int firstPauseMilliseconds = 1)
    {
        var loadArguments = new LoadArguments
        {
            ConfigurationPath = PathOf("config"),
            DefaultDataDirectory = TestDirectory,
        };

        var worker = new Worker(program ?? Program.Write(), loadArguments, Events.RecordAsync, Log)
        {
            LoadTimeout = TimeSpan.FromMilliseconds(loadTimeoutMilliseconds),
            FirstPause = TimeSpan.FromMilliseconds(firstPauseMilliseconds),
        };

        startedWorkers.Add(worker);
        await worker.StartAsync(CancellationToken.None);
        return worker;
    }
}
