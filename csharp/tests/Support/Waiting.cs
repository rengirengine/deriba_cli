using System.Diagnostics;

namespace Deribad.Tests.Support;

/// <summary>Waits for a change that another thread or process makes.</summary>
internal static class Waiting
{
    /// <summary>The time after which a test gives up waiting. A busy computer can be slow.</summary>
    public static readonly TimeSpan Limit = TimeSpan.FromSeconds(20);

    /// <summary>Repeats the check until it returns true. The test fails after <see cref="Limit"/>.</summary>
    public static async Task UntilAsync(Func<bool> check)
    {
        await ForAsync(() => check() ? "done" : null);
    }

    /// <summary>
    /// Repeats the function until it returns a value other than null, and returns this value. The test fails after
    /// <see cref="Limit"/>.
    /// </summary>
    public static Task<T> ForAsync<T>(Func<T?> read)
        where T : class
    {
        return ForAsync(() => Task.FromResult(read()));
    }

    /// <summary>Does the same for an asynchronous function.</summary>
    public static async Task<T> ForAsync<T>(Func<Task<T?>> read)
        where T : class
    {
        var waitingTime = Stopwatch.StartNew();

        while (true)
        {
            if (await read() is { } value)
            {
                return value;
            }

            Assert.IsLessThan(Limit, waitingTime.Elapsed, "The test gave up waiting.");
            await Task.Delay(20);
        }
    }
}
