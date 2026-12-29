using System.Globalization;
using System.Text;
using System.Threading.Channels;

namespace Deribad;

/// <summary>
/// Writes each log entry as a line such as "2026-12-28 07:23:33.123 [info] daemon_stopped: The recorder stopped."
///
/// <c>deriba start</c> opens the daemon log in append mode and passes it as the standard output, so that the lines of
/// the worker and of the daemon do not overwrite each other. A line that cannot be written is lost, for example
/// because the disk is full. The next line is written again when there is space.
///
/// A separate thread writes the lines. The output can block indefinitely, for example after Ctrl-S in a terminal, and
/// the daemon must still send alerts then. Lines are lost if too many of them are waiting.
/// </summary>
internal sealed class LineLogger : ILogger
{
    private const int MaximumWaitingLines = 1000;

    private readonly Channel<byte[]> waitingLines = Channel.CreateBounded<byte[]>(
        new BoundedChannelOptions(MaximumWaitingLines)
        {
            FullMode = BoundedChannelFullMode.DropWrite,
            SingleReader = true,
        });

    private readonly Stream output;
    private readonly Task writing;

    public LineLogger(Stream output)
    {
        this.output = output;

        writing = Task.Factory.StartNew(
            WriteLines, CancellationToken.None, TaskCreationOptions.LongRunning, TaskScheduler.Default);
    }

    /// <summary>The time in which <see cref="Close"/> writes the waiting lines. Tests shorten it.</summary>
    public TimeSpan CloseLimit { get; init; } = TimeSpan.FromSeconds(1);

    public IDisposable? BeginScope<TState>(TState state)
        where TState : notnull
    {
        return null;
    }

    public bool IsEnabled(LogLevel logLevel)
    {
        return logLevel >= LogLevel.Information;
    }

    public void Log<TState>(
        LogLevel logLevel,
        EventId eventId,
        TState state,
        Exception? exception,
        Func<TState, Exception?, string> formatter)
    {
        if (!IsEnabled(logLevel))
        {
            return;
        }

        string time = Clock.ToLocal(DateTimeOffset.UtcNow)
            .ToString("yyyy-MM-dd HH:mm:ss.fff", CultureInfo.InvariantCulture);

        string details = exception is null ? "" : $"\n{exception}";

        waitingLines.Writer.TryWrite(
            Encoding.UTF8.GetBytes($"{time} [{NameOf(logLevel)}] {formatter(state, exception)}{details}\n"));
    }

    /// <summary>Writes the waiting lines and ignores all later ones.</summary>
    public void Close()
    {
        waitingLines.Writer.TryComplete();
        writing.Wait(CloseLimit);
    }

    private void WriteLines()
    {
        foreach (byte[] line in waitingLines.Reader.ReadAllAsync().ToBlockingEnumerable())
        {
            try
            {
                output.Write(line);
            }
            catch (IOException)
            {
                // The daemon must continue without its log.
            }
        }
    }

    private static string NameOf(LogLevel logLevel)
    {
        return logLevel switch
        {
            LogLevel.Information => "info",
            LogLevel.Warning => "warning",
            _ => "error",
        };
    }
}
