using System.Text.Json;

namespace Deribad.Protocol;

/// <summary>
/// A request to the Go worker (wiki/developers/protocol.md). The worker can respond to several requests in a
/// different order, so the response repeats <see cref="RequestId"/>.
/// </summary>
internal sealed record WorkerRequest
{
    public required long RequestId { get; init; }

    public required string Operation { get; init; }

    public required JsonElement Arguments { get; init; }
}

/// <summary>A response of the worker with either a result or an error.</summary>
internal sealed record WorkerResponse
{
    public required long RequestId { get; init; }

    public required bool Succeeded { get; init; }

    public JsonElement? Result { get; init; }

    public WorkerError? Error { get; init; }
}

internal sealed record WorkerError
{
    public required string Kind { get; init; }

    public required string Message { get; init; }
}

/// <summary>
/// A request to the worker failed. The kind is one of the worker (wiki/developers/protocol.md) or one of the
/// constants of this class, which the daemon uses. The message has no final period.
/// </summary>
internal sealed class WorkerException(string kind, string message) : Exception(message)
{
    /// <summary>The worker did not respond in time.</summary>
    public const string DidNotAnswer = "worker_did_not_answer";

    /// <summary>The worker is not measuring at the moment.</summary>
    public const string Unavailable = "worker_unavailable";

    /// <summary>The worker is not measuring, because the daemon is stopping.</summary>
    public const string Stopping = "worker_stopping";

    /// <summary>The request exceeds the maximum length of the worker and was not sent.</summary>
    public const string RequestTooLarge = "request_too_large";

    /// <summary>A field of the result is missing or has the wrong type.</summary>
    public const string MalformedResult = "malformed_result";

    public string Kind { get; } = kind;
}

/// <summary>The arguments of an operation that has none.</summary>
internal sealed record NoArguments;

/// <summary>
/// The result of <c>worker.describe</c>: the version of the worker and its platform. The daemon includes these
/// values in the <c>daemon_started</c> event.
/// </summary>
internal sealed record WorkerDescription
{
    public required string WorkerVersion { get; init; }

    public required string OperatingSystem { get; init; }

    public required string Architecture { get; init; }
}

/// <summary>
/// The arguments of <c>configuration.load</c>. With <see cref="Files"/>, the worker uses these contents and does
/// not read the files on the disk.
/// </summary>
internal sealed record LoadArguments
{
    public required string ConfigurationPath { get; init; }

    public required string DefaultDataDirectory { get; init; }

    [System.Text.Json.Serialization.JsonIgnore(
        Condition = System.Text.Json.Serialization.JsonIgnoreCondition.WhenWritingNull)]
    public IReadOnlyDictionary<string, string>? Files { get; init; }
}

/// <summary>
/// The arguments of <c>sampling.next</c>. <see cref="After"/> is the number of the last received record, or null
/// for all records since the start of the measurement. With <see cref="SinceUnixSeconds"/>, the records start with
/// the hourly file that was the newest one at this time, and <see cref="After"/> is ignored.
/// </summary>
internal sealed record NextRecordsArguments
{
    public required long? After { get; init; }

    [System.Text.Json.Serialization.JsonIgnore(
        Condition = System.Text.Json.Serialization.JsonIgnoreCondition.WhenWritingNull)]
    public long? SinceUnixSeconds { get; init; }
}

/// <summary>
/// The result of <c>problem.place</c>: a sentence about the current problem, or null if the connection works, was
/// not measured or has a problem with an unknown location that a VPN does not explain.
/// </summary>
internal sealed record ProblemPlace
{
    public required string? Place { get; init; }
}
