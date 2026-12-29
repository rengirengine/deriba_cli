using System.Diagnostics.CodeAnalysis;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization;
using Deribad.Alerts;
using Deribad.Measuring;
using Deribad.Protocol;

namespace Deribad.Api;

// The bodies of the API responses (wiki/api.md).

/// <summary>The body of an error.</summary>
internal sealed record ErrorDocument(string ErrorMessage);

/// <summary>The response to POST /v1/stop.</summary>
internal sealed record StopDocument(bool Stopping, int DaemonProcessId);

/// <summary>The response to POST /v1/events: the event as it was recorded.</summary>
internal sealed record RecordedEventDocument(JsonObject Event);

/// <summary>The response to POST /v1/reload.</summary>
internal sealed record ReloadSummary
{
    public required bool Reloaded { get; init; }

    public required string ConfigurationPath { get; init; }

    public required int MeasuredTargetCount { get; init; }

    public required int ProbeCount { get; init; }

    public required IReadOnlyList<string> Warnings { get; init; }

    public required IReadOnlyList<string> AddedTargetIdentifiers { get; init; }

    public required IReadOnlyList<string> RemovedTargetIdentifiers { get; init; }
}

/// <summary>The response to POST /v1/alerts/test.</summary>
internal sealed record TestDeliveriesDocument(IReadOnlyList<TestDelivery> Deliveries);

/// <summary>The result of a test notification to one recipient.</summary>
internal sealed record TestDelivery
{
    public required string AlertName { get; init; }

    public required string TargetIdentifier { get; init; }

    /// <summary>The recipient in the notation of the configuration.</summary>
    public required string Recipient { get; init; }

    [JsonConverter(typeof(JsonStringEnumConverter<RecipientKind>))]
    public required RecipientKind RecipientKind { get; init; }

    public required bool Succeeded { get; init; }

    /// <summary>The error message, or null after a success.</summary>
    public required string? ErrorMessage { get; init; }

    public required long DurationMilliseconds { get; init; }
}

/// <summary>The response to GET /v1/status. Values are null until they are known.</summary>
internal sealed record StatusDocument
{
    public required int DaemonProcessId { get; init; }

    public required string DaemonVersion { get; init; }

    public required string WorkerVersion { get; init; }

    /// <summary>The reason why the daemon is not currently measuring, or null.</summary>
    public required string? WorkerProblem { get; init; }

    public required long StartedAtUnixSeconds { get; init; }

    public required string ConfigurationPath { get; init; }

    public required string? MetricsAddress { get; init; }

    /// <summary>True if the daemon is listening on its metrics address.</summary>
    public required bool IsServingMetrics { get; init; }

    public required int MeasuredTargetCount { get; init; }

    public required long? MeasuredUntilUnixSeconds { get; init; }

    public required IReadOnlyList<TargetDocument> Targets { get; init; }

    public required LastWake? LastWake { get; init; }

    public required NetworkDocument? Network { get; init; }

    public required ObservedLink? Link { get; init; }
}

internal sealed record TargetDocument
{
    public required string TargetIdentifier { get; init; }

    public required string Host { get; init; }

    public required string ProbeName { get; init; }

    public required string ProbeType { get; init; }

    public required double IntervalSeconds { get; init; }

    public required double? RouteIntervalSeconds { get; init; }

    /// <summary>The declared type omits the target identifier, which this document already contains.</summary>
    public required MinuteResults? LastMinute { get; init; }

    public required IReadOnlyList<ActiveAlert> ActiveAlerts { get; init; }
}

internal sealed record NetworkDocument(string Description, long SinceUnixSeconds);

/// <summary>The link of the latest minute and the end of this minute.</summary>
internal sealed record ObservedLink : Link
{
    [SetsRequiredMembers]
    public ObservedLink(Link link, long observedAtUnixSeconds)
        : base(link)
    {
        ObservedAtUnixSeconds = observedAtUnixSeconds;
    }

    public long ObservedAtUnixSeconds { get; }
}
