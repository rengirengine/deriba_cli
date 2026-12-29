using System.Collections.Concurrent;
using Microsoft.Extensions.Logging;

namespace Deribad.Tests.Support;

/// <summary>Keeps the entries of the daemon log, for example "[error] A delivery failed."</summary>
internal sealed class TestLog : ILogger
{
    private readonly ConcurrentQueue<string> entries = new();

    public IReadOnlyList<string> Entries => [.. entries];

    /// <summary>All entries, each on its own line.</summary>
    public string Text => string.Join('\n', entries);

    public IDisposable? BeginScope<TState>(TState state)
        where TState : notnull
    {
        return null;
    }

    public bool IsEnabled(LogLevel logLevel)
    {
        return true;
    }

    public void Log<TState>(
        LogLevel logLevel,
        EventId eventId,
        TState state,
        Exception? exception,
        Func<TState, Exception?, string> formatter)
    {
        if (logLevel >= LogLevel.Information)
        {
            entries.Enqueue($"[{logLevel.ToString().ToLowerInvariant()}] {formatter(state, exception)}");
        }
    }
}
