using System.Text.Json.Nodes;
using Deribad.Events;

namespace Deribad.Services;

/// <summary>
/// Writes the event log, a file with one JSON object per line. <c>deriba events</c> reads the file directly, so the
/// events are also available while the daemon is stopped.
///
/// Each event has the fields <c>event_number</c>, <c>occurred_at_unix_seconds</c>, <c>occurred_at_iso8601</c>,
/// <c>event_kind</c> and <c>description</c>. Further fields depend on the kind of the event.
///
/// Event numbers always increase, so a reader can continue after the last number that it has read. The next number is
/// the latest number plus one or the Unix time in milliseconds, whichever is larger. The numbers therefore increase
/// even if the clock is set back or the user deletes both files. If the files may lack the latest events, the service
/// skips a range of numbers (see <see cref="SmallestNumberAfter"/>). The first event of a new file also has the field
/// <c>follows_event_number</c>, the last number before the file. Readers use this field to detect missing events.
///
/// When the next event would increase the log beyond 4 MiB, the service renames the log to <c>events.jsonl.1</c> and
/// starts a new one. Events that clients recorded (see <see cref="ClientEvent"/>) are copied from the previous
/// <c>events.jsonl.1</c> to the new one, because the charts show them for years and they are not stored elsewhere. They
/// are deleted if the disk is too full for the copy.
///
/// An event that cannot be written, for example because the disk is full, must not stop the daemon. It is written only
/// to the daemon log. When writing succeeds again, the service first records an event with the number of lost events.
///
/// Each event is synchronized to the disk before the service continues. Otherwise, a power failure could remove an
/// event that a reader has already processed. If the clock was then set back, the next events could get lower numbers,
/// and the reader would skip them.
///
/// A power failure can leave an incomplete line at the end of the log. The service then starts a new line before the
/// next event, so that only the incomplete line is lost.
/// </summary>
internal sealed class EventLog(EventLogFile file, ILogger logger) : MailboxService
{
    // The minimum number of events that must be lost before a number could be used twice (see SmallestNumberAfter).
    private const int SmallestNumberGap = 1_000_000;

    // An external disk can need several seconds for the first write after a period of inactivity. `deriba note` waits
    // up to 10 seconds for the response of the API.
    private static readonly TimeSpan AnswerTimeout = TimeSpan.FromSeconds(9);

    // This includes events that could not be written. It is 0 before the first event.
    private long lastNumber;

    // The minimum for the next number, or 0 without a minimum.
    private long smallestNumber;

    // The number of events that could not be written since the given time, and the latest error.
    private int unwrittenEventCount;
    private long firstUnwrittenAtUnixSeconds;
    private string writeError = "";

    // True until a complete line has been written, and after each failed write. The log may then end with an incomplete
    // line.
    private bool isLineEndUnknown;

    /// <summary>
    /// Appends an event to the event log and returns it as it was written. The returned event has no number if it could
    /// not be written. The event is also written to the daemon log. If the service does not respond, the method logs an
    /// error and does not throw one, because recording an event must never stop the caller.
    /// </summary>
    public async Task<JsonObject> RecordAsync(RecorderEvent recorderEvent)
    {
        try
        {
            return await CallAsync(() => Task.FromResult(Record(recorderEvent))).WaitAsync(AnswerTimeout);
        }
        catch (Exception error) when (error is TimeoutException or ServiceNotRunningException or ServiceEndedException)
        {
            logger.LogError(
                "{Kind}: {Description} This event may be missing in the event log, " +
                "because the service that writes the log did not respond ({Reason}).",
                recorderEvent.Kind,
                recorderEvent.Description,
                error.Message);

            return ToJson(recorderEvent, Clock.NowUnixSeconds);
        }
    }

    /// <summary>Records several events in the given order.</summary>
    public async Task RecordAllAsync(IEnumerable<RecorderEvent> recorderEvents)
    {
        foreach (RecorderEvent recorderEvent in recorderEvents)
        {
            await RecordAsync(recorderEvent);
        }
    }

    protected override Task InitializeAsync(CancellationToken cancellationToken)
    {
        file.CreateDirectory();
        file.FinishInterruptedRotation();
        long lastLoggedNumber = file.LastNumber;
        lastNumber = Math.Max(lastLoggedNumber, file.LastNumberOfRotatedLog);
        smallestNumber = SmallestNumberAfter(lastNumber, lastLoggedNumber, Clock.NowUnixMilliseconds);
        unwrittenEventCount = 0;
        isLineEndUnknown = true;
        return Task.CompletedTask;
    }

    private static JsonObject ToJson(RecorderEvent recorderEvent, long nowUnixSeconds)
    {
        long occurredAt = recorderEvent.OccurredAtUnixSeconds ?? nowUnixSeconds;

        var json = new JsonObject
        {
            ["occurred_at_unix_seconds"] = occurredAt,
            ["occurred_at_iso8601"] = Clock.Iso8601(occurredAt),
            ["event_kind"] = recorderEvent.Kind,
            ["description"] = recorderEvent.Description,
        };

        foreach ((string name, JsonNode? value) in recorderEvent.Details ?? [])
        {
            json.Add(name, value?.DeepClone());
        }

        return json;
    }

    private JsonObject Record(RecorderEvent recorderEvent)
    {
        logger.LogInformation("{Kind}: {Description}", recorderEvent.Kind, recorderEvent.Description);
        long now = Clock.NowUnixSeconds;
        JsonObject json = ToJson(recorderEvent, now);

        try
        {
            AppendNoteAboutUnwrittenEvents(now);
            return Append(json);
        }
        catch (Exception error) when (EventLogFile.IsFileError(error))
        {
            RememberUnwrittenEvent(Text.DescribeError(error), now);
            return json;
        }
    }

    private void AppendNoteAboutUnwrittenEvents(long nowUnixSeconds)
    {
        if (unwrittenEventCount == 0)
        {
            return;
        }

        var note = new RecorderEvent(
            "events_not_written",
            $"From {Clock.LocalTime(firstUnwrittenAtUnixSeconds)} until now, the recorder could not write " +
            $"{Text.DescribeCount(unwrittenEventCount, "event", "events")} to the event log ({writeError}). " +
            $"You may find {(unwrittenEventCount == 1 ? "this event" : "these events")} in the recorder log.",
            new JsonObject { ["unwritten_event_count"] = unwrittenEventCount });

        Append(ToJson(note, nowUnixSeconds));
        logger.LogInformation("The recorder can write to the event log {Path} again.", file.Description);
        unwrittenEventCount = 0;
    }

    // Returns a copy of the event with its number. The number is not used again after a failed write, because the
    // complete event may nevertheless be in the log.
    private JsonObject Append(JsonObject json)
    {
        long previousNumber = lastNumber;
        lastNumber = Math.Max(Math.Max(previousNumber + 1, smallestNumber), Clock.NowUnixMilliseconds);
        var numbered = (JsonObject)json.DeepClone();
        numbered.Insert(0, "event_number", lastNumber);
        file.RotateIfFull(Json.WriteObject(numbered).Length + 1);

        // The file is searched only until this service has written a line. After that, the size is sufficient, because
        // the log is empty only after a rotation or if the user deleted it.
        if (isLineEndUnknown ? file.HasNoEvent : file.SizeBytes == 0)
        {
            numbered["follows_event_number"] = previousNumber;
        }

        byte[] line = [.. LineEndBeforeNextEvent(), .. Json.WriteObject(numbered), (byte)'\n'];
        isLineEndUnknown = true;
        file.Append(line);
        isLineEndUnknown = false;
        return numbered;
    }

    private ReadOnlySpan<byte> LineEndBeforeNextEvent()
    {
        if (!isLineEndUnknown || !file.EndsWithIncompleteLine)
        {
            return [];
        }

        logger.LogWarning(
            "The last line of the event log {Path} is incomplete, for example because of a power failure. " +
            "The recorder writes the next event to a new line.",
            file.Description);

        return "\n"u8;
    }

    private void RememberUnwrittenEvent(string reason, long nowUnixSeconds)
    {
        if (unwrittenEventCount == 0)
        {
            firstUnwrittenAtUnixSeconds = nowUnixSeconds;

            logger.LogError(
                "The recorder cannot write to the event log {Path}: {Reason}. " +
                "Until the recorder can write to the file again, it writes the events only to this log.",
                file.Description,
                reason);
        }

        unwrittenEventCount++;
        writeError = reason;
    }

    // Returns the minimum for the number of the next event, or 0 without a minimum.
    //
    // The log may have been deleted or replaced with an older copy. The Unix time in milliseconds is normally larger
    // than all numbers used before. This is not the case if the latest number is ahead of the clock, because the
    // clock was wrong at some time. The latest number is also unknown if only the rotated log exists. In both cases,
    // the method skips a range of numbers. A part of the range is random, so that restoring the same copy twice does
    // not produce the same numbers twice.
    private static long SmallestNumberAfter(long lastNumber, long lastLoggedNumber, long nowUnixMilliseconds)
    {
        bool isAheadOfClock = lastNumber > nowUnixMilliseconds;
        bool isLogDeleted = lastNumber > 0 && lastLoggedNumber == 0;

        return isAheadOfClock || isLogDeleted
            ? Math.Max(lastNumber, nowUnixMilliseconds) + SmallestNumberGap + Random.Shared.Next(SmallestNumberGap)
            : 0;
    }
}
