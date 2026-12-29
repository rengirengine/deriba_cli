using System.Text.Json.Nodes;
using Deribad.Events;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class EventLogRotationTests : EventLogTestBase
{
    // The error numbers are the same on macOS and Linux.
    private const int InputOutputError = 5;
    private const int DiskFullError = 28;

    private const string OldNote = """{"event_kind":"note","description":"An old note.","event_number":1}""" + "\n";

    private const string OldLoadTest =
        """{"event_kind":"load_test","description":"An old test.","event_number":2}""" + "\n";

    private const string OldAlert =
        """{"event_kind":"alert_raised","description":"An old alert.","event_number":3}""" + "\n";

    private const string NoteOfLog =
        """{"event_kind":"note","description":"A note of the log.","event_number":4}""" + "\n";

    [TestMethod]
    public async Task A_full_log_is_renamed_and_a_new_one_is_started()
    {
        EventLog eventLog = await StartEventLogAsync(maximumBytes: 1_000);
        IReadOnlyList<JsonObject> recordedEvents = await RecordEventsAsync(eventLog, 20);
        Assert.IsLessThanOrEqualTo(1_000, new FileInfo(EventLogPath).Length);
        Assert.IsLessThanOrEqualTo(1_000, new FileInfo(RotatedPath).Length);

        // The rotation must not lose events, and the latest event is in the current log.
        IReadOnlyList<JsonObject> current = ReadEvents(EventLogPath);
        Assert.AreEqual("Event 20.", DescriptionOf(current[^1]));
        JsonObject[] written = [.. ReadEvents(RotatedPath), .. current];
        AssertSameEvents(recordedEvents.TakeLast(written.Length), written);
    }

    [TestMethod]
    public async Task A_log_that_is_a_symbolic_link_is_rotated_by_the_size_of_its_target()
    {
        Directory.CreateDirectory(Path.GetDirectoryName(EventLogPath)!);
        File.WriteAllText(PathOf("target"), "");
        File.CreateSymbolicLink(EventLogPath, PathOf("target"));
        EventLog eventLog = await StartEventLogAsync(maximumBytes: 1_000);
        await RecordEventsAsync(eventLog, 20);
        Assert.IsTrue(File.Exists(RotatedPath));
    }

    [TestMethod]
    public async Task The_notes_and_the_load_tests_stay_in_the_log_after_several_rotations()
    {
        EventLog eventLog = await StartEventLogAsync(maximumBytes: 1_000);
        List<JsonObject> recordedEvents = [];

        for (int number = 1; number <= 60; number++)
        {
            string kind = number switch { 1 or 30 => "note", 2 => "load_test", _ => "test_event" };
            recordedEvents.Add(await eventLog.RecordAsync(new RecorderEvent(kind, $"Event {number}.")));
        }

        IReadOnlyList<JsonObject> previous = ReadEvents(RotatedPath);

        // The remaining events are those of the current and the previous log. Each event occurs only once.
        JsonObject[] keptEvents = [recordedEvents[0], recordedEvents[1], recordedEvents[29]];
        int oldestIndex = recordedEvents.FindIndex(recorded => NumberOf(recorded) == NumberOf(previous[3]));
        Assert.IsGreaterThan(40, oldestIndex);

        AssertSameEvents(
            [.. keptEvents, .. recordedEvents.Skip(oldestIndex)], [.. previous, .. ReadEvents(EventLogPath)]);

        AssertOnlyBothLogsExist();
    }

    [TestMethod]
    public async Task The_rotated_log_keeps_the_newest_10_000_notes_of_older_logs()
    {
        static string Note(int number)
        {
            return $$"""{"event_kind":"note","description":"Note {{number}}.","event_number":{{number}}}""" + "\n";
        }

        File.WriteAllText(RotatedPath, string.Concat(Enumerable.Range(1, 10_003).Select(Note)));
        File.WriteAllText(EventLogPath, Note(10_004));
        await RecordBeyondTheMaximumAsync();

        // The range contains the 10,000 notes of the older logs and the note of the log.
        Assert.AreSequenceEqual(
            Enumerable.Range(4, 10_001).Select(number => (long)number), ReadEvents(RotatedPath).Select(NumberOf));
    }

    // Each row contains the log, the rotated log and the new rotated log at the time of the crash, followed by the
    // expected contents of the log and the rotated log after the next start. Null means that the file does not exist.
    [TestMethod]
    [DataRow(NoteOfLog, OldNote + OldAlert, OldNote + """{"event_kind":""", NoteOfLog, OldNote + OldAlert,
        DisplayName = "The crash occurred while the new rotated log was written")]
    [DataRow(NoteOfLog, OldNote + OldAlert, OldNote + NoteOfLog, NoteOfLog, OldNote + OldAlert,
        DisplayName = "The crash occurred before the first file was renamed")]
    [DataRow(null, NoteOfLog, OldNote + NoteOfLog, null, OldNote + NoteOfLog,
        DisplayName = "The crash occurred before the second file was renamed")]
    [DataRow(null, OldNote + NoteOfLog, null, null, OldNote + NoteOfLog,
        DisplayName = "The crash occurred after both files were renamed")]
    public async Task The_next_start_finishes_a_rotation_that_a_crash_interrupted(
        string? log, string? rotatedLog, string? newRotatedLog, string? expectedLog, string? expectedRotatedLog)
    {
        WriteIfGiven(EventLogPath, log);
        WriteIfGiven(RotatedPath, rotatedLog);
        WriteIfGiven(RotatedPath + ".new", newRotatedLog);
        await StartEventLogAsync();

        Assert.AreEqual(expectedLog, ReadIfExists(EventLogPath));
        Assert.AreEqual(expectedRotatedLog, ReadIfExists(RotatedPath));
        Assert.IsFalse(File.Exists(RotatedPath + ".new"));
    }

    [TestMethod]
    public async Task A_log_that_cannot_be_rotated_continues_to_grow()
    {
        // The service can neither read nor replace a directory.
        Directory.CreateDirectory(RotatedPath);
        EventLog eventLog = await StartEventLogAsync(maximumBytes: 1_000);
        IReadOnlyList<JsonObject> recordedEvents = await RecordEventsAsync(eventLog, 20);
        AssertSameEvents(recordedEvents, ReadEvents(EventLogPath));
        AssertOnlyBothLogsExist();
    }

    // Each row contains the rotated log and the expected text about deleted events in the daemon log, or null if
    // nothing is logged. The disk has enough space for new events, but not for a copy of the log.
    [TestMethod]
    [DataRow(null, null)]
    [DataRow(OldAlert, null)]
    [DataRow(OldNote + OldAlert, "1 older note, load test or repair")]
    [DataRow(OldNote + OldLoadTest + OldAlert, "2 older notes, load tests and repairs")]
    public async Task A_rotation_on_a_full_disk_renames_the_log_and_deletes_the_older_notes(
        string? rotatedLog, string? deletedEvents)
    {
        WriteIfGiven(EventLogPath, NoteOfLog);
        WriteIfGiven(RotatedPath, rotatedLog);
        JsonObject recorded = await RecordBeyondTheMaximumAsync(FailForCopies(DiskFullError));

        Assert.AreEqual(NoteOfLog, File.ReadAllText(RotatedPath));
        AssertSameEvents([recorded], ReadEvents(EventLogPath));
        Assert.AreEqual(4, (long)recorded["follows_event_number"]!);
        AssertOnlyBothLogsExist();

        string[] expectedWarnings = deletedEvents is null
            ? []
            :
            [
                $"[warning] The recorder deleted {deletedEvents} from {Text.DescribePath(RotatedPath)}, because the " +
                "disk is full.",
            ];

        Assert.AreSequenceEqual(expectedWarnings, Warnings());
    }

    [TestMethod]
    public async Task A_rotation_that_fails_for_another_reason_keeps_the_log_and_the_older_notes()
    {
        WriteIfGiven(EventLogPath, NoteOfLog);
        WriteIfGiven(RotatedPath, OldNote);
        JsonObject recorded = await RecordBeyondTheMaximumAsync(FailForCopies(InputOutputError));

        AssertRotationFailed("input/output error");
        Assert.AreEqual(OldNote, File.ReadAllText(RotatedPath));
        AssertSameEvents([JsonNode.Parse(NoteOfLog)!.AsObject(), recorded], ReadEvents(EventLogPath));
        AssertOnlyBothLogsExist();
    }

    [TestMethod]
    public async Task A_log_that_cannot_be_renamed_continues_to_grow()
    {
        WriteIfGiven(EventLogPath, NoteOfLog);

        // The copy succeeds, but the rename fails, because the rotated path is a directory.
        JsonObject recorded = await RecordBeyondTheMaximumAsync((path, content, mode) =>
        {
            if (path.EndsWith(".new", StringComparison.Ordinal))
            {
                Directory.CreateDirectory(RotatedPath);
            }

            WriteSynchronously(path, content, mode);
        });

        AssertRotationFailed("is a directory");
        AssertSameEvents([JsonNode.Parse(NoteOfLog)!.AsObject(), recorded], ReadEvents(EventLogPath));
        AssertOnlyBothLogsExist();
    }

    [TestMethod]
    public async Task The_copy_of_the_log_and_the_event_are_written_with_the_function_that_waits_for_the_disk()
    {
        WriteIfGiven(EventLogPath, NoteOfLog);
        List<(string Path, FileMode Mode)> writes = [];

        await RecordBeyondTheMaximumAsync((path, content, mode) =>
        {
            writes.Add((path, mode));
            WriteSynchronously(path, content, mode);
        });

        Assert.AreSequenceEqual([(RotatedPath + ".new", FileMode.Create), (EventLogPath, FileMode.Append)], writes);
    }

    // Returns a function that fails for the copy of the log and leaves an incomplete file.
    private static WriteFile FailForCopies(int errorNumber)
    {
        return (path, content, mode) =>
        {
            if (path.EndsWith(".new", StringComparison.Ordinal))
            {
                File.WriteAllText(path, "{");
                throw new IOException("The disk failed.", errorNumber);
            }

            WriteSynchronously(path, content, mode);
        };
    }

    // Records an event that causes a rotation, and returns it.
    private async Task<JsonObject> RecordBeyondTheMaximumAsync(WriteFile? write = null)
    {
        EventLog eventLog = await StartEventLogAsync(write, maximumBytes: 100);
        return await eventLog.RecordAsync(new RecorderEvent("test_event", "This event does not fit."));
    }

    private void AssertRotationFailed(string reason)
    {
        Assert.AreSequenceEqual(
            [
                $"[warning] The recorder could not move the events in {Text.DescribePath(EventLogPath)} to " +
                $"{Text.DescribePath(EventLogFile.RotatedPathOf(EventLogPath))}: {reason}. " +
                "The event log continues to grow until the recorder can move them.",
            ],
            Warnings());
    }

    private IEnumerable<string> Warnings()
    {
        return Log.Entries.Where(entry => entry.StartsWith("[warning]", StringComparison.Ordinal));
    }

    private void AssertOnlyBothLogsExist()
    {
        Assert.AreSequenceEqual(
            [EventLogPath, RotatedPath],
            Directory.EnumerateFileSystemEntries(TestDirectory).Order(StringComparer.Ordinal));
    }

    private static string? ReadIfExists(string path)
    {
        return File.Exists(path) ? File.ReadAllText(path) : null;
    }
}
