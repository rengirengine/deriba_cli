using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.RegularExpressions;

namespace Deribad.Events;

/// <summary>
/// Validates the events that clients record with POST /v1/events: notes of the user (<c>deriba note</c>), load tests
/// (<c>deriba load --measure</c>) and repairs. The daemon records all other events.
///
/// The request body is a JSON object with the fields <c>event_kind</c>, <c>description</c> and, optionally,
/// <c>details</c>:
/// <code>{"event_kind": "note", "description": "Moved the router to the hallway."}</code> The description is one line
/// of 1 to 500 characters. The details are an object of at most 16 fields with names in snake_case. The values are
/// numbers, strings, booleans or null. The details must not contain the fields that the daemon sets, such as the number
/// and the time of the event.
/// </summary>
internal static partial class ClientEvent
{
    private const int MaximumDescriptionCharacters = 500;
    private const int MaximumDetailCount = 16;
    private const int MaximumDetailNameCharacters = 64;
    private const int MaximumDetailTextCharacters = 500;

    private static readonly string[] ReservedFields =
    [
        "event_number",
        "follows_event_number",
        "occurred_at_unix_seconds",
        "occurred_at_iso8601",
        "event_kind",
        "description",
    ];

    private static readonly string[] RequestFields = ["event_kind", "description", "details"];

    /// <summary>
    /// The event kinds that clients can record. The event log keeps these events longer than others.
    /// </summary>
    public static IReadOnlyList<string?> Kinds { get; } = ["load_test", "note", "repair"];

    /// <summary>
    /// Returns the event in a request body with a trimmed description. Throws a <see cref="RequestRefusedException"/>
    /// if the body is invalid.
    /// </summary>
    public static RecorderEvent FromRequestBody(byte[] requestBody)
    {
        JsonObject json = Decode(requestBody);
        string? unknownField = json.Select(field => field.Key).Except(RequestFields).Order(StringComparer.Ordinal)
            .FirstOrDefault();

        if (unknownField is not null)
        {
            throw Refuse(
                $"the request body contains the unknown field {Json.Quote(unknownField)}. " +
                "The available fields are event_kind, description and details");
        }

        return new RecorderEvent(ReadKind(json), ReadDescription(json), ReadDetails(json));
    }

    private static JsonObject Decode(byte[] requestBody)
    {
        try
        {
            return Json.ReadObject(requestBody)
                ?? throw Refuse("the request body must be a JSON object with the fields event_kind and description");
        }
        catch (JsonException error)
        {
            throw Refuse($"the request body is not valid JSON ({error.Message.TrimEnd('.')})");
        }
    }

    private static string ReadKind(JsonObject json)
    {
        string? kind = Json.ReadString(json, "event_kind");

        return kind is not null && Kinds.Contains(kind)
            ? kind
            : throw Refuse(
                "event_kind must have one of the values " +
                Text.JoinWithAnd([.. Kinds.Select(known => Json.Quote(known!))]));
    }

    private static string ReadDescription(JsonObject json)
    {
        string description = Json.ReadString(json, "description")?.Trim()
            ?? throw Refuse("description must be a string");

        if (description == "")
        {
            throw Refuse("description must not be empty");
        }

        if (Text.CountCharacters(description) > MaximumDescriptionCharacters)
        {
            throw Refuse($"description must not be longer than {MaximumDescriptionCharacters} characters");
        }

        return ControlCharacter().IsMatch(description)
            ? throw Refuse("description must be one line without control characters")
            : description;
    }

    private static JsonObject ReadDetails(JsonObject json)
    {
        if (!json.TryGetPropertyValue("details", out JsonNode? node))
        {
            return [];
        }

        if (node is not JsonObject details)
        {
            throw Refuse("details must be a JSON object");
        }

        if (details.Count > MaximumDetailCount)
        {
            throw Refuse($"details must not have more than {MaximumDetailCount} fields");
        }

        string? problem = details.OrderBy(detail => detail.Key, StringComparer.Ordinal)
            .Select(detail => DescribeProblem(detail.Key, detail.Value))
            .FirstOrDefault(problem => problem is not null);

        return problem is null ? details : throw Refuse(problem);
    }

    // Returns null if the detail is valid.
    private static string? DescribeProblem(string name, JsonNode? value)
    {
        if (ReservedFields.Contains(name))
        {
            return $"details must not contain {name}, because the recorder sets this field itself";
        }

        if (!SnakeCaseName().IsMatch(name) || name.Length > MaximumDetailNameCharacters)
        {
            return $"the name of the detail {Json.Quote(name)} must consist of at most {MaximumDetailNameCharacters} " +
                "lowercase letters, digits and underscores, and begin with a letter";
        }

        return IsDetailValue(value)
            ? null
            : $"the detail {name} must be a number, a boolean, null or a string of at most " +
              $"{MaximumDetailTextCharacters} characters without control characters";
    }

    private static bool IsDetailValue(JsonNode? value)
    {
        return value?.GetValueKind() switch
        {
            null or JsonValueKind.True or JsonValueKind.False => true,
            // Readers of the event log cannot represent a number such as 1e999.
            JsonValueKind.Number => value.AsValue().TryGetValue(out double number) && double.IsFinite(number),
            JsonValueKind.String => IsDetailText(value.GetValue<string>()),
            _ => false,
        };
    }

    private static bool IsDetailText(string text)
    {
        return Text.CountCharacters(text) <= MaximumDetailTextCharacters && !ControlCharacter().IsMatch(text);
    }

    private static RequestRefusedException Refuse(string message)
    {
        return new RequestRefusedException(StatusCodes.Status400BadRequest, message);
    }

    [GeneratedRegex(@"[\x00-\x1f\x7f]")]
    private static partial Regex ControlCharacter();

    [GeneratedRegex(@"\A[a-z][a-z0-9_]*\z")]
    private static partial Regex SnakeCaseName();
}
