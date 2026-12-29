using System.Collections.Immutable;
using System.Diagnostics.CodeAnalysis;
using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>The content of <c>alerts.json</c>.</summary>
internal sealed record SavedAlertState
{
    public required int FormatVersion { get; init; }

    public required IReadOnlyList<SavedActiveAlert> ActiveAlerts { get; init; }

    public required IReadOnlyList<SavedHistory> Histories { get; init; }
}

internal sealed record SavedActiveAlert
{
    public required string TargetIdentifier { get; init; }

    public required string AlertName { get; init; }

    public required long RaisedAtUnixSeconds { get; init; }
}

internal sealed record SavedHistory : MeasuredTarget
{
    public required int Capacity { get; init; }

    public required IReadOnlyList<HistoryMinute> Minutes { get; init; }

    public required bool CompleteSinceStart { get; init; }

    public required string? Address { get; init; }
}

/// <summary>
/// Saves the active alerts and the recent minutes of their targets to <c>alerts.json</c> in the state directory. After
/// a restart, the daemon therefore does not raise an active alert again, and it can clear alerts that ended while it
/// was stopped.
/// </summary>
internal static class AlertStateFile
{
    private const int FormatVersion = 3;

    /// <summary>Returns the path of the file in the state directory.</summary>
    public static string PathIn(string stateDirectory)
    {
        return Path.Combine(stateDirectory, "alerts.json");
    }

    /// <summary>
    /// Writes the state to a temporary file and renames it. A crash during the write cannot damage the existing file.
    /// Returns an error message such as "cannot write the file ~/alerts.json: no space left on device", or null after a
    /// success.
    /// </summary>
    public static string? Save(string path, TrackedAlerts tracked)
    {
        var state = new SavedAlertState
        {
            FormatVersion = FormatVersion,
            ActiveAlerts =
            [
                .. TrackedAlerts.InOrder(tracked.ActiveAlerts).Select(active => new SavedActiveAlert
                {
                    TargetIdentifier = active.Key.TargetIdentifier,
                    AlertName = active.Key.AlertName,
                    RaisedAtUnixSeconds = active.Value,
                }),
            ],
            Histories =
            [
                .. from history in tracked.Histories
                orderby history.Key
                select new SavedHistory
                {
                    TargetIdentifier = history.Key,
                    Host = history.Value.Method.Host,
                    ProbeType = history.Value.Method.ProbeType,
                    IpVersion = history.Value.Method.IpVersion,
                    Settings = history.Value.Method.Settings,
                    Capacity = history.Value.Capacity,
                    Minutes = history.Value.Minutes,
                    CompleteSinceStart = history.Value.CompleteSinceStart,
                    Address = history.Value.Address,
                },
            ],
        };

        string temporaryPath = path + ".new";

        try
        {
            Directory.CreateDirectory(Path.GetDirectoryName(path)!);
            File.WriteAllBytes(temporaryPath, JsonSerializer.SerializeToUtf8Bytes(state, Json.Types.SavedAlertState));
            File.Move(temporaryPath, path, overwrite: true);
            return null;
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            TryDelete(temporaryPath);
            return $"cannot write the file {Text.DescribePath(path)}: {Text.DescribeError(error)}";
        }
    }

    /// <summary>
    /// Reads the saved state. The state is empty if the file does not exist, as at the first start. Returns an error
    /// message if the file cannot be used.
    /// </summary>
    public static bool TryLoad(
        string path, [NotNullWhen(true)] out TrackedAlerts? tracked, [NotNullWhen(false)] out string? errorMessage)
    {
        tracked = null;
        errorMessage = null;

        try
        {
            tracked = Decode(File.ReadAllBytes(path));
        }
        catch (Exception error) when (error is FileNotFoundException or DirectoryNotFoundException)
        {
            tracked = new TrackedAlerts();
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            errorMessage = $"cannot read the file {Text.DescribePath(path)}: {Text.DescribeError(error)}";
        }
        catch (Exception error) when (error is JsonException or FormatException)
        {
            errorMessage = $"cannot use the file {Text.DescribePath(path)}: {error.Message.TrimEnd('.')}";
        }

        return errorMessage is null;
    }

    private static TrackedAlerts Decode(byte[] text)
    {
        JsonObject json = Json.ReadObject(text)
            ?? throw new FormatException("the file does not contain a JSON object");

        // The version is checked first, because the fields of another version can differ.
        if (Json.ReadWholeNumber(json, "format_version") is { } version and not FormatVersion)
        {
            throw new FormatException($"the format version is {version} instead of {FormatVersion}");
        }

        SavedAlertState saved;

        try
        {
            saved = json.Deserialize(Json.Types.SavedAlertState)!;
        }
        catch (JsonException error)
        {
            // The message of .NET contains the names of C# types.
            throw new FormatException($"a field is missing or has the wrong type (at {error.Path})", error);
        }

        if (saved.Histories.FirstOrDefault(history => history.Capacity < 1) is { } malformed)
        {
            throw new FormatException(
                $"the number of minutes to store for the target {malformed.TargetIdentifier} is {malformed.Capacity} " +
                "instead of at least 1");
        }

        try
        {
            return new TrackedAlerts
            {
                ActiveAlerts = saved.ActiveAlerts.ToImmutableDictionary(
                    active => new AlertOfTarget(active.TargetIdentifier, active.AlertName),
                    active => active.RaisedAtUnixSeconds),
                Histories = saved.Histories.ToImmutableDictionary(
                    history => history.TargetIdentifier,
                    history => new History(history.Method, history.Capacity)
                    {
                        Minutes = [.. history.Minutes],
                        CompleteSinceStart = history.CompleteSinceStart,
                        Address = history.Address,
                    }),
            };
        }
        catch (ArgumentException)
        {
            throw new FormatException("the file contains the same alert or target twice");
        }
    }

    private static void TryDelete(string path)
    {
        try
        {
            File.Delete(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // The next save writes the file again.
        }
    }
}
