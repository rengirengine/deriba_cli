using System.Threading.Channels;
using Deribad.Events;

namespace Deribad.Tests.Support;

/// <summary>Replaces the event log and keeps the events for the test.</summary>
internal sealed class EventCollector
{
    private readonly Channel<RecorderEvent> events = Channel.CreateUnbounded<RecorderEvent>();

    /// <summary>True if there is an event that the test has not read.</summary>
    public bool HasNext => events.Reader.TryPeek(out _);

    /// <summary>The function that a service receives for its events.</summary>
    public Task RecordAsync(RecorderEvent recorderEvent)
    {
        events.Writer.TryWrite(recorderEvent);
        return Task.CompletedTask;
    }

    /// <summary>Waits for the next event and returns it.</summary>
    public async Task<RecorderEvent> NextAsync()
    {
        return await events.Reader.ReadAsync().AsTask().WaitAsync(Waiting.Limit);
    }

    /// <summary>Fails if there is an event that the test has not read.</summary>
    public void AssertEmpty()
    {
        Assert.IsFalse(events.Reader.TryRead(out RecorderEvent? next), $"unexpected event: {next?.Description}");
    }
}
