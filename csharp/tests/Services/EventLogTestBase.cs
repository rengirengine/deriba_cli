using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Services;
using Deribad.Tests.Support;
using Microsoft.Extensions.Logging.Abstractions;

namespace Deribad.Tests.Services;

/// <summary>Runs <see cref="EventLog"/> with files in the directory of the test.</summary>
public abstract class EventLogTestBase : DirectoryTest
{
    protected string EventLogPath => PathOf("events.jsonl");

    protected string RotatedPath => EventLogFile.RotatedPathOf(EventLogPath);

    private protected TestLog Log { get; } = new();

    /// <summary>The function with which the daemon writes its files.</summary>
    private protected static WriteFile WriteSynchronously { get; } = new EventLogFile("", NullLogger.Instance).Write;

    /// <summary>Creates the service with the log at <see cref="EventLogPath"/>.</summary>
    private protected EventLog NewEventLog(
        WriteFile? write = null, int maximumBytes = EventLogFile.DefaultMaximumBytes, string? path = null)
    {
        var file = new EventLogFile(path ?? EventLogPath, Log)
        {
            MaximumBytes = maximumBytes,
            Write = write ?? WriteSynchronously,
        };

        return new EventLog(file, Log);
    }

    /// <summary>Creates and starts the service.</summary>
    private protected async Task<EventLog> StartEventLogAsync(
        WriteFile? write = null, int maximumBytes = EventLogFile.DefaultMaximumBytes, string? path = null)
    {
        EventLog eventLog = NewEventLog(write, maximumBytes, path);
        await eventLog.StartAsync(CancellationToken.None);
        return eventLog;
    }

    /// <summary>
    /// Records events with the descriptions "Event 1.", "Event 2." and so on, and returns them as they were written.
    /// </summary>
    private protected static async Task<IReadOnlyList<JsonObject>> RecordEventsAsync(EventLog eventLog, int count)
    {
        List<JsonObject> recordedEvents = [];

        for (int number = 1; number <= count; number++)
        {
            recordedEvents.Add(await eventLog.RecordAsync(new RecorderEvent("test_event", $"Event {number}.")));
        }

        return recordedEvents;
    }

    /// <summary>Returns the events in a file. The test fails if a line is not a JSON object.</summary>
    protected static IReadOnlyList<JsonObject> ReadEvents(string path)
    {
        return [.. File.ReadLines(path).Select(line => JsonNode.Parse(line)!.AsObject())];
    }

    /// <summary>Compares events without regard to the order of their fields.</summary>
    protected static void AssertSameEvents(IEnumerable<JsonObject> expected, IEnumerable<JsonObject> actual)
    {
        Assert.AreSequenceEqual(expected, actual, EqualityComparer<JsonObject>.Create(JsonNode.DeepEquals));
    }

    protected static long NumberOf(JsonObject recordedEvent)
    {
        return (long)recordedEvent["event_number"]!;
    }

    protected static string KindOf(JsonObject recordedEvent)
    {
        return (string)recordedEvent["event_kind"]!;
    }

    protected static string DescriptionOf(JsonObject recordedEvent)
    {
        return (string)recordedEvent["description"]!;
    }

    /// <summary>
    /// Writes the text to the file and creates its directory if necessary. If the text is null, no file is written.
    /// </summary>
    protected static void WriteIfGiven(string path, string? text)
    {
        if (text is not null)
        {
            Directory.CreateDirectory(Path.GetDirectoryName(path)!);
            File.WriteAllText(path, text);
        }
    }
}
