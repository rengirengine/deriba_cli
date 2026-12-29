using System.Diagnostics.CodeAnalysis;
using System.Text.Json.Serialization;

namespace Deribad.Protocol;

/// <summary>The result of <c>sampling.next</c>.</summary>
internal sealed record NextRecords
{
    /// <summary>The records in the order of their numbers, including kinds that the daemon does not use.</summary>
    [AllowNull]
    public required IReadOnlyList<WorkerRecord> Records { get; init => field = value ?? []; }

    /// <summary>True if the log no longer contains all records after the requested number.</summary>
    public required bool RecordsAreMissing { get; init; }

    /// <summary>The error message while the worker cannot write its results to the disk, or null.</summary>
    public required string? Problem { get; init; }

    /// <summary>The number of the last record, or null if there are no records.</summary>
    [JsonIgnore]
    public long? LastRecordNumber => Records.Count == 0 ? null : Records[^1].RecordNumber;

    /// <summary>
    /// The records that the daemon uses. The first record of a file repeats the targets and the network, so it is
    /// returned as two records. Its network is null if the worker has not determined it yet.
    /// </summary>
    [JsonIgnore]
    public IEnumerable<WorkerRecord> UsedRecords
    {
        get
        {
            foreach (WorkerRecord record in Records)
            {
                if (record is FileStartedRecord started)
                {
                    yield return new TargetsRecord
                    {
                        RecordNumber = started.RecordNumber,
                        UnixSeconds = started.UnixSeconds,
                        Targets = started.Targets,
                    };

                    if (started.Network is not null)
                    {
                        yield return new NetworkRecord
                        {
                            RecordNumber = started.RecordNumber,
                            UnixSeconds = started.UnixSeconds,
                            Network = started.Network,
                        };
                    }
                }
                else if (record.GetType() != typeof(WorkerRecord))
                {
                    yield return record;
                }
            }
        }
    }
}

/// <summary>
/// A record of the worker. The field <c>kind</c> determines the type. A record of a kind that the daemon does not
/// use has this base type.
/// </summary>
[JsonPolymorphic(TypeDiscriminatorPropertyName = "kind", IgnoreUnrecognizedTypeDiscriminators = true)]
[JsonDerivedType(typeof(FileStartedRecord), "file_started")]
[JsonDerivedType(typeof(TargetsRecord), "targets")]
[JsonDerivedType(typeof(NetworkRecord), "network")]
[JsonDerivedType(typeof(MinuteRecord), "minute")]
[JsonDerivedType(typeof(PauseRecord), "pause")]
[JsonDerivedType(typeof(ClockSetBackRecord), "clock_set_back")]
internal record WorkerRecord
{
    public required long RecordNumber { get; init; }
}

/// <summary>The first record of a file, which repeats the current targets and the current network.</summary>
internal sealed record FileStartedRecord : WorkerRecord
{
    public required double UnixSeconds { get; init; }

    [AllowNull]
    public required IReadOnlyList<MeasuredTarget> Targets { get; init => field = value ?? []; }

    public required Network? Network { get; init; }
}

/// <summary>The targets that the worker measures from <see cref="UnixSeconds"/> on.</summary>
internal sealed record TargetsRecord : WorkerRecord
{
    public required double UnixSeconds { get; init; }

    [AllowNull]
    public required IReadOnlyList<MeasuredTarget> Targets { get; init => field = value ?? []; }
}

/// <summary>The network that the computer uses from <see cref="UnixSeconds"/> on.</summary>
internal sealed record NetworkRecord : WorkerRecord
{
    public required double UnixSeconds { get; init; }

    public required Network Network { get; init; }
}

/// <summary>The route of the computer to the internet.</summary>
internal sealed record Network
{
    /// <summary>False without a route to the internet.</summary>
    public required bool IsConnected { get; init; }

    /// <summary>The interfaces of a VPN that the traffic uses.</summary>
    [AllowNull]
    public required IReadOnlyList<string> TunnelInterfaceNames { get; init => field = value ?? []; }

    /// <summary>One line of text for the user.</summary>
    public required string Description { get; init; }

    // A record compares lists by reference. The names must be compared by content.
    public bool Equals(Network? other)
    {
        return other is not null
            && IsConnected == other.IsConnected
            && Description == other.Description
            && TunnelInterfaceNames.SequenceEqual(other.TunnelInterfaceNames);
    }

    public override int GetHashCode()
    {
        return HashCode.Combine(IsConnected, Description);
    }
}

/// <summary>
/// A period without measurements. <see cref="Cause"/> is "sleep" if the computer was asleep, and "stop" if the
/// recorder was not running. A clock that was set forward is also recorded as "sleep".
/// </summary>
internal sealed record PauseRecord : WorkerRecord
{
    public required double StartedUnixSeconds { get; init; }

    public required double EndedUnixSeconds { get; init; }

    public required string Cause { get; init; }
}

/// <summary>
/// The clock was set back to <see cref="ToUnixSeconds"/>, so earlier records can have later times than the
/// following ones.
/// </summary>
internal sealed record ClockSetBackRecord : WorkerRecord
{
    public required double ToUnixSeconds { get; init; }
}

/// <summary>The results of all targets in a minute.</summary>
internal sealed record MinuteRecord : WorkerRecord
{
    public required long StartUnixSeconds { get; init; }

    /// <summary>The link to the router at the end of the minute, or null if it was not read.</summary>
    public required Link? Link { get; init; }

    [AllowNull]
    public required IReadOnlyList<TargetMinute> Targets { get; init => field = value ?? []; }

    [JsonIgnore]
    public long EndUnixSeconds => StartUnixSeconds + Clock.MinuteSeconds;
}

/// <summary>
/// The results of the pings in a minute, limited to the fields that the daemon uses. Unknown values are null.
/// </summary>
internal record MinuteResults
{
    /// <summary>The IP address of the latest ping.</summary>
    public required string? Address { get; init; }

    /// <summary>The number of sent pings, including the lost ones.</summary>
    public required int Sent { get; init; }

    public required int Lost { get; init; }

    /// <summary>The number of pings that could not be sent. They are not counted in the other fields.</summary>
    public required int NotSent { get; init; }

    public required double MeasuredSeconds { get; init; }

    public required double? LossPercent { get; init; }

    /// <summary>The most frequent reason for lost pings.</summary>
    public required string? Reason { get; init; }

    public required double? MedianMilliseconds { get; init; }

    public required double? JitterMilliseconds { get; init; }

    public required double? FastestMilliseconds { get; init; }

    public required double? SlowestMilliseconds { get; init; }

    /// <summary>The latest error message with this reason.</summary>
    public required string? Message { get; init; }
}

/// <summary>The results of a target in a minute.</summary>
internal sealed record TargetMinute : MinuteResults
{
    public required string TargetIdentifier { get; init; }
}

/// <summary>The link between the computer and its router during a minute.</summary>
internal record Link
{
    /// <summary>
    /// The interface that is connected to the router. It is null without a route to the internet and if the
    /// interface is unknown.
    /// </summary>
    public required string? InterfaceName { get; init; }

    /// <summary>The point-to-point interfaces of the traffic to the internet, as with a VPN.</summary>
    [AllowNull]
    public required IReadOnlyList<string> TunnelInterfaceNames { get; init => field = value ?? []; }

    /// <summary>
    /// The traffic of the interface during the minute, or null if the worker cannot read it.
    /// </summary>
    public required double? ReceivedBitsPerSecond { get; init; }

    public required double? SentBitsPerSecond { get; init; }

    /// <summary>
    /// The Wi-Fi connection at the end of the minute, or null if the interface does not use Wi-Fi.
    /// </summary>
    public required Wifi? Wifi { get; init; }
}

/// <summary>
/// The Wi-Fi connection between the computer and its router. Unknown fields are null. macOS does not provide
/// <see cref="NetworkName"/> and <see cref="AccessPoint"/> to programs without permission for Location Services.
/// </summary>
internal sealed record Wifi
{
    public required string? NetworkName { get; init; }

    public required string? AccessPoint { get; init; }

    public required int? Channel { get; init; }

    public required double? BandGigahertz { get; init; }

    public required int? ChannelWidthMegahertz { get; init; }

    public required double? SignalDbm { get; init; }

    public required double? NoiseDbm { get; init; }

    public required double? TransmitRateMegabitsPerSecond { get; init; }

    public required string? PhyMode { get; init; }
}
