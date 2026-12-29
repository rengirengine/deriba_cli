using System.Collections.Immutable;
using System.Diagnostics.CodeAnalysis;
using System.Text.Json.Serialization;

namespace Deribad.Protocol;

// The JSON encoder of Go writes an empty list as null if the list was never created. The lists and maps of these
// types convert null to an empty value.

/// <summary>The result of <c>configuration.load</c>.</summary>
internal sealed record LoadedConfiguration
{
    public required string ConfigurationPath { get; init; }

    /// <summary>
    /// The contents of the configuration files in base64, by path. <see cref="Services.Worker"/> passes them to
    /// the next worker.
    /// </summary>
    [AllowNull]
    public required IReadOnlyDictionary<string, string> Files
    {
        get;
        init => field = value ?? ImmutableDictionary<string, string>.Empty;
    }

    [AllowNull]
    public required IReadOnlyList<string> Warnings { get; init => field = value ?? []; }

    [AllowNull]
    public required IReadOnlyList<Target> Targets { get; init => field = value ?? []; }

    [AllowNull]
    public required IReadOnlyList<Alert> Alerts { get; init => field = value ?? []; }

    public required MailSettings Mail { get; init; }
}

/// <summary>
/// The settings for email notifications, which are sent with the sendmail program. Settings that are missing
/// from the configuration are empty strings.
/// </summary>
internal sealed record MailSettings
{
    public required string Sender { get; init; }

    public required string SendmailProgram { get; init; }
}

/// <summary>
/// The method with which a target is measured. If one of the values changes, the new results of the target are not
/// comparable with the earlier ones.
///
/// <paramref name="Settings"/> contains the settings of the configuration that affect what a ping measures, such
/// as the port. <paramref name="IpVersion"/> is null if the version is not fixed.
/// </summary>
internal sealed record MeasurementMethod(
    string Host, string ProbeType, int? IpVersion, IReadOnlyDictionary<string, string> Settings)
{
    // A record compares dictionaries by reference. The settings must be compared by content.
    public bool Equals(MeasurementMethod? other)
    {
        return other is not null
            && Host == other.Host
            && ProbeType == other.ProbeType
            && IpVersion == other.IpVersion
            && Settings.Count == other.Settings.Count
            && Settings.All(setting =>
                other.Settings.TryGetValue(setting.Key, out string? value) && value == setting.Value);
    }

    public override int GetHashCode()
    {
        return HashCode.Combine(Host, ProbeType, IpVersion, Settings.Count);
    }
}

/// <summary>
/// A target with its measurement method. The loaded configuration, the records and the saved state of the alerts
/// use the same fields.
/// </summary>
internal record MeasuredTarget
{
    public required string TargetIdentifier { get; init; }

    public required string Host { get; init; }

    public required string ProbeType { get; init; }

    public required int? IpVersion { get; init; }

    [AllowNull]
    public required IReadOnlyDictionary<string, string> Settings
    {
        get;
        init => field = value ?? ImmutableDictionary<string, string>.Empty;
    }

    [JsonIgnore]
    public MeasurementMethod Method => new(Host, ProbeType, IpVersion, Settings);
}

/// <summary>A target of the loaded configuration.</summary>
internal sealed record Target : MeasuredTarget
{
    public required string ProbeName { get; init; }

    /// <summary>The time between two pings to the target.</summary>
    public required double IntervalSeconds { get; init; }

    /// <summary>The time between two pings to the same router, or null if the route is not measured.</summary>
    public required double? RouteIntervalSeconds { get; init; }

    [AllowNull]
    public required IReadOnlyList<string> AlertNames { get; init => field = value ?? []; }

    /// <summary>
    /// The recipients of the <c>alertee</c> setting, who receive notifications in addition to the recipients of
    /// each alert.
    /// </summary>
    [AllowNull]
    public required IReadOnlyList<Recipient> AdditionalRecipients { get; init => field = value ?? []; }
}

/// <summary>
/// An alert of the loaded configuration. The pattern applies to the packet loss if <see cref="AlertType"/> is
/// "loss", and to the median round-trip time if it is "rtt".
/// </summary>
internal sealed record Alert
{
    public required string AlertName { get; init; }

    public required string AlertType { get; init; }

    public required string Pattern { get; init; }

    public required string PatternExplanation { get; init; }

    /// <summary>The number of latest minutes that the worker needs to evaluate the pattern.</summary>
    public required int HistoryMinutesNeeded { get; init; }

    [AllowNull]
    public required IReadOnlyList<Recipient> RecipientList { get; init => field = value ?? []; }

    public required bool EdgeTriggered { get; init; }

    public required string Comment { get; init; }
}

internal enum RecipientKind
{
    [JsonStringEnumMemberName("desktop_notification")]
    DesktopNotification,

    [JsonStringEnumMemberName("email")]
    Email,

    [JsonStringEnumMemberName("program")]
    Program,
}

/// <summary>
/// A recipient of alert notifications: the desktop, an email address or a program. Fields that do not apply to the
/// kind are empty strings.
/// </summary>
internal sealed record Recipient
{
    [JsonConverter(typeof(JsonStringEnumConverter<RecipientKind>))]
    public required RecipientKind RecipientKind { get; init; }

    public required string EmailAddress { get; init; }

    public required string ProgramPath { get; init; }

    /// <summary>
    /// The recipient in the notation of the configuration, which events and the API also use: "notification", the
    /// email address, or "|" followed by the path of the program.
    /// </summary>
    [JsonIgnore]
    public string WrittenForm => RecipientKind switch
    {
        RecipientKind.DesktopNotification => "notification",
        RecipientKind.Email => EmailAddress,
        _ => "|" + ProgramPath,
    };
}
