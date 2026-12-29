using System.Text.Json;
using System.Text.Json.Nodes;

namespace Deribad.Events;

/// <summary>Writes a file and waits until the disk has stored it. Throws an exception if this fails.</summary>
internal delegate void WriteFile(string path, byte[] content, FileMode mode);

/// <summary>
/// The file of the event log and its rotated log <c>events.jsonl.1</c>. Each line is a JSON object.
/// <see cref="Services.EventLog"/> determines what is written.
/// </summary>
internal sealed class EventLogFile(string path, ILogger logger)
{
    /// <summary>The size limit of a log. The next event would otherwise increase the log beyond it.</summary>
    public const int DefaultMaximumBytes = 4 * 1024 * 1024;

    // The maximum number of client events that are copied to the rotated log. Without this limit, a script that records
    // many notes could fill the disk.
    private const int MaximumKeptEvents = 10_000;

    // The number of bytes at the end of a log that are searched for the latest events. Event lines are much shorter.
    private const int LatestEventsSearchBytes = 64 * 1024;

    // The number of the error "no space left on device" on macOS and Linux.
    private const int DiskFullError = 28;

    private const byte LineFeed = (byte)'\n';

    private readonly string rotatedPath = RotatedPathOf(path);
    private readonly string newRotatedPath = RotatedPathOf(path) + ".new";

    public int MaximumBytes { get; init; } = DefaultMaximumBytes;

    /// <summary>Tests replace this function to simulate a full disk.</summary>
    public WriteFile Write { get; init; } = WriteSynchronously;

    /// <summary>The path for messages, with an abbreviated home directory.</summary>
    public string Description { get; } = Text.DescribePath(path);

    /// <summary>The size of the log, or 0 if it does not exist, because the next event creates it.</summary>
    public long SizeBytes
    {
        get
        {
            var file = new FileInfo(path);

            // The size of a symbolic link is the length of its text, so the size of its target is required.
            FileSystemInfo? target = file.LinkTarget is null ? file : file.ResolveLinkTarget(returnFinalTarget: true);
            return target is FileInfo { Exists: true } log ? log.Length : 0;
        }
    }

    /// <summary>The highest event number at the end of the log, or 0 if there is none.</summary>
    public long LastNumber => LastNumberIn(path);

    /// <summary>The highest event number at the end of the rotated log, or 0 if there is none.</summary>
    public long LastNumberOfRotatedLog => LastNumberIn(rotatedPath);

    /// <summary>
    /// True if the log ends with an incomplete line, as after a power failure or a partial write. The next event would
    /// otherwise be appended to that line, and readers could not parse either of them.
    /// </summary>
    public bool EndsWithIncompleteLine => ReadEnd(path, maximumBytes: 1) is [not LineFeed];

    /// <summary>
    /// True if no complete event can be found at the end of the log.
    /// </summary>
    public bool HasNoEvent => LatestEventsIn(path).Count == 0;

    /// <summary>Returns the path of the rotated log.</summary>
    public static string RotatedPathOf(string path)
    {
        return path + ".1";
    }

    /// <summary>
    /// Returns the latest complete event in the log or, if it does not contain one, in the rotated log. Returns null if
    /// neither file contains a complete event.
    /// </summary>
    public static JsonObject? LatestEventIn(string path)
    {
        return LatestEventsIn(path).LastOrDefault() ?? LatestEventsIn(RotatedPathOf(path)).LastOrDefault();
    }

    /// <summary>Creates the directory of the log.</summary>
    public void CreateDirectory()
    {
        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(path)!);
        }
        catch (Exception error) when (IsFileError(error))
        {
            logger.LogError(
                "The recorder cannot create the directory of the event log {Path}: {Reason}.",
                Description,
                Text.DescribeError(error));
        }
    }

    /// <summary>
    /// Completes a rotation that a crash interrupted. If the log does not exist, the crash occurred between the two
    /// renames, and the new file is complete. If the log exists, the new file is obsolete, because the next rotation
    /// writes it again.
    /// </summary>
    public void FinishInterruptedRotation()
    {
        try
        {
            if (File.Exists(path))
            {
                File.Delete(newRotatedPath);
            }
            else if (File.Exists(newRotatedPath))
            {
                File.Move(newRotatedPath, rotatedPath, overwrite: true);
            }
        }
        catch (Exception error) when (IsFileError(error))
        {
            // The next rotation writes the file again.
        }
    }

    /// <summary>Appends text to the log. Throws an exception if this fails.</summary>
    public void Append(byte[] text)
    {
        Write(path, text, FileMode.Append);
    }

    /// <summary>
    /// Rotates the log if a line of the given length would increase it beyond the maximum. If the rotation fails, the
    /// log continues to grow, because a large file is preferable to lost events.
    /// </summary>
    public void RotateIfFull(int nextLineBytes)
    {
        long sizeBytes = SizeBytes;

        if (sizeBytes == 0 || sizeBytes + nextLineBytes <= MaximumBytes)
        {
            return;
        }

        try
        {
            Rotate();
        }
        catch (Exception error) when (IsFileError(error))
        {
            TryDeleteNewRotatedLog();

            logger.LogWarning(
                "The recorder could not move the events in {Path} to {RotatedPath}: {Reason}. " +
                "The event log continues to grow until the recorder can move them.",
                Description,
                Text.DescribePath(rotatedPath),
                Text.DescribeError(error));
        }
    }

    /// <summary>Returns true for an error of the file system.</summary>
    public static bool IsFileError(Exception error)
    {
        return error is IOException or UnauthorizedAccessException;
    }

    // Replaces the rotated log with the client events of the previous rotated log, followed by the current log.
    //
    // The new rotated log is first written under a temporary name. The current log is renamed before the new file, so
    // that readers never find an event in both files and a crash does not lose events.
    private void Rotate()
    {
        List<byte[]> keptLines = File.Exists(rotatedPath) ? LinesOfClientEvents(File.ReadAllBytes(rotatedPath)) : [];
        byte[] log = File.ReadAllBytes(path);

        try
        {
            Write(newRotatedPath, [.. keptLines.SelectMany(line => line.Append(LineFeed)), .. log], FileMode.Create);
        }
        catch (IOException error) when (error.HResult == DiskFullError)
        {
            TryDeleteNewRotatedLog();
            RenameLogOnFullDisk(keptLines.Count);
            return;
        }

        File.Move(path, rotatedPath, overwrite: true);
        File.Move(newRotatedPath, rotatedPath, overwrite: true);
    }

    // Renames the current log to the rotated log, which requires no additional space. This also frees the space of the
    // previous rotated log and deletes the client events in it.
    private void RenameLogOnFullDisk(int deletedEventCount)
    {
        File.Move(path, rotatedPath, overwrite: true);

        if (deletedEventCount > 0)
        {
            logger.LogWarning(
                "The recorder deleted {Events} from {RotatedPath}, because the disk is full.",
                Text.DescribeCount(
                    deletedEventCount, "older note, load test or repair", "older notes, load tests and repairs"),
                Text.DescribePath(rotatedPath));
        }
    }

    private void TryDeleteNewRotatedLog()
    {
        try
        {
            File.Delete(newRotatedPath);
        }
        catch (Exception error) when (IsFileError(error))
        {
            // The next rotation writes the file again.
        }
    }

    // O_SYNC of the operating system: a power failure must not remove an event that a reader has already processed.
    private static void WriteSynchronously(string path, byte[] content, FileMode mode)
    {
        using var file = new FileStream(path, new FileStreamOptions
        {
            Mode = mode,
            Access = FileAccess.Write,
            Share = FileShare.ReadWrite | FileShare.Delete,
            Options = FileOptions.WriteThrough,
            BufferSize = 0,
        });

        file.Write(content);
    }

    // Returns the lines of the latest client events.
    private static List<byte[]> LinesOfClientEvents(byte[] text)
    {
        return
        [
            .. SplitLines(text)
                .Where(line => TryDecode(line) is { } decoded
                    && ClientEvent.Kinds.Contains(Json.ReadString(decoded, "event_kind")))
                .TakeLast(MaximumKeptEvents),
        ];
    }

    // A line that the user edited can lack its number.
    private static long LastNumberIn(string path)
    {
        return LatestEventsIn(path)
            .Select(latest => Json.ReadWholeNumber(latest, "event_number") ?? 0)
            .DefaultIfEmpty()
            .Max();
    }

    // Returns the events at the end of the file, the oldest first. The first and the last line of the text can be
    // incomplete. They are then not valid JSON and are ignored.
    private static List<JsonObject> LatestEventsIn(string path)
    {
        return [.. SplitLines(ReadEnd(path, LatestEventsSearchBytes)).Select(TryDecode).OfType<JsonObject>()];
    }

    // Returns an empty array if the file cannot be read. The daemon must be able to start without its event log.
    private static byte[] ReadEnd(string path, int maximumBytes)
    {
        try
        {
            using var file = new FileStream(
                path, FileMode.Open, FileAccess.Read, FileShare.ReadWrite | FileShare.Delete);

            byte[] end = new byte[Math.Min(file.Length, maximumBytes)];
            file.Seek(-end.Length, SeekOrigin.End);
            file.ReadExactly(end);
            return end;
        }
        catch (Exception error) when (IsFileError(error))
        {
            return [];
        }
    }

    private static List<byte[]> SplitLines(byte[] text)
    {
        List<byte[]> lines = [];

        foreach (Range range in text.AsSpan().Split(LineFeed))
        {
            byte[] line = text[range];

            if (line.Length > 0)
            {
                lines.Add(line);
            }
        }

        return lines;
    }

    // Returns null if the line is not an event.
    private static JsonObject? TryDecode(byte[] line)
    {
        try
        {
            JsonObject? json = Json.ReadObject(line);
            return json is not null && Json.ReadString(json, "event_kind") is not null ? json : null;
        }
        catch (JsonException)
        {
            return null;
        }
    }
}
