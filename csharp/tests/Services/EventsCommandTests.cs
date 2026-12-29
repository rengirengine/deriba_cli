using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Programs;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

/// <summary>
/// The daemon writes the event log, and <c>deriba events</c> reads it. A program that continues after the number of the
/// latest event that it has read must receive each event exactly once.
/// </summary>
[TestClass]
public sealed class EventsCommandTests : EventLogTestBase
{
    // `deriba events` reads the log in this directory of XDG_STATE_HOME.
    private string LogOfCommand => PathOf("deriba/events.jsonl");

    [TestMethod]
    public async Task Deriba_events_after_a_number_continues_after_each_event_of_the_recorder()
    {
        // The service rotates the log several times and keeps the note.
        EventLog eventLog = await StartEventLogAsync(path: LogOfCommand, maximumBytes: 1_000);
        long noteNumber = await RecordAndReadAsync(eventLog, "note", 0);
        long lastNumber = noteNumber;

        for (int count = 1; count <= 21; count++)
        {
            lastNumber = await RecordAndReadAsync(eventLog, "alert_matched", lastNumber);
        }

        Assert.AreEqual(noteNumber, NumberOf(ReadEvents(EventLogFile.RotatedPathOf(LogOfCommand))[0]));
        Assert.IsTrue((bool)(await ReadEventsAfterAsync(noteNumber))["events_are_missing"]!);

        // The user deletes the latest event, which the program has already read. The program then receives all events,
        // because the user could also have restored an older copy of the log.
        await eventLog.StopAsync();
        string[] lines = File.ReadAllLines(LogOfCommand);
        Assert.HasCount(2, lines);
        File.WriteAllText(LogOfCommand, lines[0] + "\n");
        eventLog = await StartEventLogAsync(path: LogOfCommand, maximumBytes: 1_000);
        JsonObject started = await eventLog.RecordAsync(new RecorderEvent("daemon_started", "An event."));
        JsonObject[] allEvents = [.. ReadEvents(EventLogFile.RotatedPathOf(LogOfCommand)), .. ReadEvents(LogOfCommand)];
        AssertSameEvents([started], [allEvents[^1]]);
        JsonObject answer = await ReadEventsAfterAsync(lastNumber);
        AssertSameEvents(allEvents, EventsOf(answer));
        Assert.IsTrue((bool)answer["events_are_missing"]!);

        // The clock was an hour ahead when a power failure left an incomplete line.
        await eventLog.StopAsync();
        long futureNumber = NumberOf(started) + 3_600_000;

        File.AppendAllText(LogOfCommand, $$"""
            {"event_kind":"note","description":"An event of the future.","event_number":{{futureNumber}}}
            {"event_ki
            """);

        JsonObject future = EventsOf(await ReadEventsAfterAsync(NumberOf(started))).Single();
        Assert.AreEqual(futureNumber, NumberOf(future));
        eventLog = await StartEventLogAsync(path: LogOfCommand, maximumBytes: 1_000);

        Assert.IsGreaterThanOrEqualTo(
            futureNumber + 1_000_000, await RecordAndReadAsync(eventLog, "daemon_started", futureNumber));
    }

    // Records an event, checks that a program that has read all events before it receives only this one, and returns
    // the number of the event.
    private async Task<long> RecordAndReadAsync(EventLog eventLog, string kind, long lastNumber)
    {
        JsonObject recorded = await eventLog.RecordAsync(new RecorderEvent(kind, "An event."));
        JsonObject answer = await ReadEventsAfterAsync(lastNumber);
        AssertSameEvents([recorded], EventsOf(answer));
        Assert.IsFalse((bool)answer["events_are_missing"]!);
        Assert.AreEqual(NumberOf(recorded), (long)answer["last_event_number"]!);
        Assert.HasCount(3, answer);
        return NumberOf(recorded);
    }

    private async Task<JsonObject> ReadEventsAfterAsync(long number)
    {
        string program = Environment.GetEnvironmentVariable("DERIBA_TEST_WORKER_PROGRAM") ?? "";

        if (program == "")
        {
            Assert.Inconclusive("DERIBA_TEST_WORKER_PROGRAM is not set (make test sets it to bin/deriba)");
        }

        string[] directoryVariables = ["HOME", "XDG_CONFIG_HOME", "XDG_DATA_HOME", "XDG_STATE_HOME"];

        using var deriba = ChildProcess.Start(
            program,
            ["events", "--after", $"{number}", "--json"],
            "/dev/null",
            directoryVariables.ToDictionary(variable => variable, _ => TestDirectory));

        string output = await new StreamReader(deriba.Output).ReadToEndAsync();
        Assert.AreEqual(0, await deriba.ExitStatus, output);
        return JsonNode.Parse(output)!.AsObject();
    }

    private static IEnumerable<JsonObject> EventsOf(JsonObject answer)
    {
        return answer["events"]!.AsArray().Select(one => one!.AsObject());
    }
}
