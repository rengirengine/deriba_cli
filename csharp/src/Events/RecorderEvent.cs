using System.Text.Json.Nodes;

namespace Deribad.Events;

/// <summary>
/// An event for the event log. The kind is in snake_case, and the description is a sentence for the user. The details
/// depend on the kind.
/// </summary>
internal sealed record RecorderEvent(string Kind, string Description, JsonObject? Details = null)
{
    /// <summary>
    /// The time of the measurement for an event about measurements. All other events have the time at which the event
    /// log receives them.
    /// </summary>
    public long? OccurredAtUnixSeconds { get; init; }
}
