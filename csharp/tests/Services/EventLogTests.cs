using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class EventLogTests : EventLogTestBase
{
    // The clock was wrong when the event of the future was recorded, so its number is higher than the current time.
    private const long PastNumber = 1_700_000_000_000;
    private const long FutureNumber = 4_000_000_000_000;

    private const string PastLine =
        """{"event_kind":"note","description":"An event of the past.","event_number":1700000000000}""" + "\n";

    private const string FutureLine =
        """{"event_kind":"note","description":"An event of the future.","event_number":4000000000000}""" + "\n";

    // The user removed the number of this event.
    private const string LineWithoutNumber = """{"event_kind":"daemon_stopped","description":"Stopped."}""" + "\n";

    private const string HalfLine = """{"description":"Raised.","event_ki""";

    [TestMethod]
    public async Task Events_are_appended_as_JSON_lines_with_their_time_kind_and_description()
    {
        string path = PathOf("state/events.jsonl");
        EventLog eventLog = await StartEventLogAsync(path: path);

        JsonObject woke = await eventLog.RecordAsync(new RecorderEvent(
            "computer_woke", "The computer was asleep.", new JsonObject { ["slept_seconds"] = 600 }));

        JsonObject raised = await eventLog.RecordAsync(new RecorderEvent(
            "alert_raised", "packetloss raised.", new JsonObject { ["target_identifier"] = "A" }));

        IReadOnlyList<JsonObject> written = ReadEvents(path);
        AssertSameEvents([woke, raised], written);
        Assert.AreEqual("computer_woke", KindOf(written[0]));
        Assert.AreEqual("The computer was asleep.", DescriptionOf(written[0]));
        Assert.AreEqual(600, (int)written[0]["slept_seconds"]!);
        Assert.AreEqual("alert_raised", KindOf(written[1]));
        Assert.AreEqual("A", (string)written[1]["target_identifier"]!);

        Assert.AreEqual(
            Clock.Iso8601((long)written[0]["occurred_at_unix_seconds"]!),
            (string)written[0]["occurred_at_iso8601"]!);

        Assert.MatchesRegex(@"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$", (string)written[0]["occurred_at_iso8601"]!);

        Assert.AreSequenceEqual(
            [
                "[information] computer_woke: The computer was asleep.",
                "[information] alert_raised: packetloss raised.",
            ],
            Log.Entries);
    }

    // The computer woke 10 minutes before the daemon received the record.
    [TestMethod]
    public async Task An_event_about_the_measurements_has_the_time_of_its_record()
    {
        long recordedAtUnixMilliseconds = Clock.NowUnixMilliseconds;
        long wokeAtUnixSeconds = (recordedAtUnixMilliseconds / 1000) - 600;
        EventLog eventLog = await StartEventLogAsync();

        JsonObject woke = await eventLog.RecordAsync(
            new RecorderEvent("computer_woke", "The computer was asleep.", new JsonObject { ["slept_seconds"] = 3600 })
            {
                OccurredAtUnixSeconds = wokeAtUnixSeconds,
            });

        AssertSameEvents([woke], ReadEvents(EventLogPath));
        Assert.AreEqual(wokeAtUnixSeconds, (long)woke["occurred_at_unix_seconds"]!);
        Assert.AreEqual(Clock.Iso8601(wokeAtUnixSeconds), (string)woke["occurred_at_iso8601"]!);
        // The numbers have the order in which the events were recorded, not the order of their times.
        Assert.IsGreaterThanOrEqualTo(recordedAtUnixMilliseconds, NumberOf(woke));
    }

    [TestMethod]
    public async Task The_number_of_an_event_is_the_time_in_milliseconds_or_the_last_number_plus_one()
    {
        EventLog eventLog = await StartEventLogAsync();
        long startedAtUnixMilliseconds = Clock.NowUnixMilliseconds;
        IReadOnlyList<JsonObject> recordedEvents = await RecordEventsAsync(eventLog, 50);

        AssertSameEvents(recordedEvents, ReadEvents(EventLogPath));
        long[] numbers = [.. recordedEvents.Select(NumberOf)];
        Assert.AreSequenceEqual(numbers.Distinct().Order(), numbers);
        Assert.IsGreaterThanOrEqualTo(startedAtUnixMilliseconds, numbers[0]);
        Assert.IsLessThanOrEqualTo(Clock.NowUnixMilliseconds + 50, numbers[^1]);
    }

    // Each row contains the log, the rotated log and the expected follows_event_number. Null means that the file or the
    // field does not exist.
    [TestMethod]
    [DataRow(null, null, 0L)]
    [DataRow("", null, 0L)]
    [DataRow(HalfLine, null, 0L)]
    [DataRow(null, LineWithoutNumber, 0L)]
    [DataRow(LineWithoutNumber, null, null)]
    [DataRow(PastLine, null, null)]
    [DataRow(PastLine + HalfLine, null, null)]
    public async Task The_first_number_is_the_time_if_the_log_contains_the_latest_number(
        string? log, string? rotatedLog, long? expectedFollowsNumber)
    {
        long startedAtUnixMilliseconds = Clock.NowUnixMilliseconds;
        JsonObject started = await RecordStartAfterAsync(log, rotatedLog);

        // The upper limit assumes that the test takes less than a minute.
        Assert.IsInRange(startedAtUnixMilliseconds, startedAtUnixMilliseconds + 60_000, NumberOf(started));
        Assert.AreEqual(expectedFollowsNumber, (long?)started["follows_event_number"]);
    }

    // The range starts after the highest number in the files or after the current time, whichever is higher.
    [TestMethod]
    [DataRow(null, PastLine, PastNumber, PastNumber)]
    [DataRow(FutureLine, PastLine, FutureNumber, null)]
    [DataRow(FutureLine + LineWithoutNumber + HalfLine, null, FutureNumber, null)]
    [DataRow(PastLine, FutureLine, FutureNumber, null)]
    [DataRow(null, FutureLine, FutureNumber, FutureNumber)]
    [DataRow("", FutureLine, FutureNumber, FutureNumber)]
    [DataRow(HalfLine, FutureLine, FutureNumber, FutureNumber)]
    public async Task A_range_of_numbers_is_skipped_if_the_files_may_lack_the_latest_number(
        string? log, string? rotatedLog, long highestNumber, long? expectedFollowsNumber)
    {
        long rangeStart = Math.Max(Clock.NowUnixMilliseconds, highestNumber);
        JsonObject started = await RecordStartAfterAsync(log, rotatedLog);

        // The upper limit assumes that the test takes less than a minute.
        Assert.IsInRange(rangeStart + 1_000_000, rangeStart + 2_060_000, NumberOf(started));
        Assert.AreEqual(expectedFollowsNumber, (long?)started["follows_event_number"]);
    }

    [TestMethod]
    public async Task No_number_returns_after_an_older_copy_of_the_log_was_restored()
    {
        List<long> numbers = [];

        for (int restoration = 1; restoration <= 3; restoration++)
        {
            File.WriteAllText(EventLogPath, FutureLine);
            EventLog eventLog = await StartEventLogAsync();
            numbers.AddRange((await RecordEventsAsync(eventLog, 5)).Select(NumberOf));
            await eventLog.StopAsync();
        }

        Assert.HasCount(15, numbers.Distinct());
    }

    [TestMethod]
    public async Task The_first_event_of_each_file_contains_the_last_number_before_the_file()
    {
        EventLog eventLog = await StartEventLogAsync(maximumBytes: 1_000);
        IReadOnlyList<JsonObject> recordedEvents = await RecordEventsAsync(eventLog, 20);
        Assert.AreEqual(0, (long)recordedEvents[0]["follows_event_number"]!);

        foreach (string path in new[] { RotatedPath, EventLogPath })
        {
            IReadOnlyList<JsonObject> written = ReadEvents(path);

            JsonObject eventBefore = recordedEvents
                .TakeWhile(recorded => NumberOf(recorded) != NumberOf(written[0]))
                .Last();

            Assert.AreEqual(NumberOf(eventBefore), (long)written[0]["follows_event_number"]!);
            Assert.DoesNotContain(later => later.ContainsKey("follows_event_number"), written.Skip(1));
        }
    }

    [TestMethod]
    public async Task The_numbers_continue_after_the_user_deleted_the_log_of_a_running_recorder()
    {
        EventLog eventLog = await StartEventLogAsync(maximumBytes: 1_000);
        JsonObject lastDeletedEvent = (await RecordEventsAsync(eventLog, 4))[^1];
        File.Delete(EventLogPath);
        IReadOnlyList<JsonObject> eventsAfterDeletion = await RecordEventsAsync(eventLog, 4);

        Assert.AreEqual(NumberOf(lastDeletedEvent), (long)eventsAfterDeletion[0]["follows_event_number"]!);
        Assert.IsGreaterThan(NumberOf(lastDeletedEvent), NumberOf(eventsAfterDeletion[0]));
        // The size of the deleted log must not cause a rotation.
        AssertSameEvents(eventsAfterDeletion, ReadEvents(EventLogPath));

        // The user can also empty the log instead of deleting it.
        File.WriteAllText(EventLogPath, "");
        JsonObject next = await eventLog.RecordAsync(new RecorderEvent("test_event", "The log is empty."));
        Assert.AreEqual(NumberOf(eventsAfterDeletion[^1]), (long)next["follows_event_number"]!);
        AssertSameEvents([next], ReadEvents(EventLogPath));
    }

    [TestMethod]
    public async Task When_the_log_cannot_be_written_the_recorder_continues_and_counts_the_lost_events()
    {
        string directory = PathOf("state");
        string path = Path.Combine(directory, "events.jsonl");
        EventLog eventLog = await StartEventLogAsync(path: path);
        JsonObject eventBefore = await eventLog.RecordAsync(new RecorderEvent("before", "Written."));

        // The directory is replaced with a file, so all writes fail, as on a full disk. Removing the write permission
        // is not sufficient, because the tests run as root in a container.
        Directory.Delete(directory, recursive: true);
        File.WriteAllText(directory, "");

        JsonObject lost = await eventLog.RecordAsync(
            new RecorderEvent("during", "Not written.", new JsonObject { ["slept_seconds"] = 5 }));

        await eventLog.RecordAsync(new RecorderEvent("during", "Not written either."));
        Assert.AreEqual("during", KindOf(lost));
        Assert.AreEqual(5, (int)lost["slept_seconds"]!);
        Assert.IsFalse(lost.ContainsKey("event_number"));
        Assert.IsTrue(eventLog.IsRunning);

        File.Delete(directory);
        Directory.CreateDirectory(directory);
        await eventLog.RecordAsync(new RecorderEvent("after", "Written again."));
        IReadOnlyList<JsonObject> written = ReadEvents(path);
        Assert.AreSequenceEqual(["events_not_written", "after"], written.Select(KindOf));
        Assert.AreEqual(2, (int)written[0]["unwritten_event_count"]!);

        Assert.MatchesRegex(
            @"^From \d{4}-\d\d-\d\d \d\d:\d\d:\d\d [+-]\d\d:\d\d until now, the recorder could not write 2 events " +
            @"to the event log \([a-z ]+\)\. You may find these events in the recorder log\.$",
            DescriptionOf(written[0]));

        // The numbers of the lost events are not used again.
        Assert.IsGreaterThan(NumberOf(eventBefore) + 2, NumberOf(written[0]));
        Assert.IsGreaterThan(NumberOf(written[0]), NumberOf(written[1]));
    }

    [TestMethod]
    public async Task After_a_power_failure_the_next_event_starts_a_new_line_behind_the_half_line()
    {
        File.WriteAllText(EventLogPath, PastLine + HalfLine);
        EventLog eventLog = await StartEventLogAsync();
        await RecordEventsAsync(eventLog, 2);

        // The incomplete line remains in the log, and readers skip it.
        string text = File.ReadAllText(EventLogPath);
        Assert.StartsWith(PastLine + HalfLine + "\n", text);
        string[] newLines = text[(PastLine + HalfLine + "\n").Length..].Split('\n');
        Assert.HasCount(3, newLines);
        Assert.AreEqual("Event 1.", DescriptionOf(JsonNode.Parse(newLines[0])!.AsObject()));
        Assert.AreEqual("Event 2.", DescriptionOf(JsonNode.Parse(newLines[1])!.AsObject()));
        Assert.AreEqual("", newLines[2]);
    }

    [TestMethod]
    public async Task A_log_that_ends_with_a_complete_line_does_not_get_an_empty_line()
    {
        File.WriteAllText(EventLogPath, LineWithoutNumber);
        EventLog eventLog = await StartEventLogAsync();
        await eventLog.RecordAsync(new RecorderEvent("daemon_started", "Started."));
        Assert.HasCount(3, File.ReadAllText(EventLogPath).Split('\n'));
        Assert.AreSequenceEqual(["daemon_stopped", "daemon_started"], ReadEvents(EventLogPath).Select(KindOf));
    }

    [TestMethod]
    public async Task Recording_without_a_running_event_log_never_stops_the_caller()
    {
        var eventLog = new EventLog(new EventLogFile(EventLogPath, Log), Log);
        JsonObject recorded = await eventLog.RecordAsync(new RecorderEvent("orphan", "Nobody listens."));
        Assert.AreEqual("orphan", KindOf(recorded));
        Assert.AreEqual("Nobody listens.", DescriptionOf(recorded));
        Assert.IsFalse(recorded.ContainsKey("event_number"));

        Assert.Contains(
            "[error] orphan: Nobody listens. This event may be missing in the event log, " +
            "because the service that writes the log did not respond",
            Log.Text);
    }

    private async Task<JsonObject> RecordStartAfterAsync(string? log, string? rotatedLog)
    {
        WriteIfGiven(EventLogPath, log);
        WriteIfGiven(RotatedPath, rotatedLog);
        EventLog eventLog = await StartEventLogAsync();
        return await eventLog.RecordAsync(new RecorderEvent("daemon_started", "Started."));
    }
}
