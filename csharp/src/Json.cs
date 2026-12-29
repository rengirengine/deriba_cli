using System.Text.Encodings.Web;
using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization;
using Deribad.Alerts;
using Deribad.Api;
using Deribad.Protocol;

namespace Deribad;

/// <summary>
/// The types that the daemon reads and writes as JSON. The compiler generates the code for them, because a
/// program without a runtime cannot inspect its types while it runs.
///
/// A field that is missing, has the wrong type or is null although the type does not permit it causes a
/// <see cref="JsonException"/>. Unknown fields are ignored, so a newer worker can add fields.
/// </summary>
[JsonSourceGenerationOptions(
    PropertyNamingPolicy = JsonKnownNamingPolicy.SnakeCaseLower,
    RespectNullableAnnotations = true,
    AllowOutOfOrderMetadataProperties = true)]
[JsonSerializable(typeof(WorkerRequest))]
[JsonSerializable(typeof(WorkerResponse))]
[JsonSerializable(typeof(NoArguments))]
[JsonSerializable(typeof(WorkerDescription))]
[JsonSerializable(typeof(LoadArguments))]
[JsonSerializable(typeof(LoadedConfiguration))]
[JsonSerializable(typeof(NextRecordsArguments))]
[JsonSerializable(typeof(NextRecords))]
[JsonSerializable(typeof(EvaluateArguments))]
[JsonSerializable(typeof(AlertEvaluations))]
[JsonSerializable(typeof(ProblemPlace))]
[JsonSerializable(typeof(SavedAlertState))]
[JsonSerializable(typeof(StatusDocument))]
[JsonSerializable(typeof(StopDocument))]
[JsonSerializable(typeof(ReloadSummary))]
[JsonSerializable(typeof(TestDeliveriesDocument))]
[JsonSerializable(typeof(RecordedEventDocument))]
[JsonSerializable(typeof(ErrorDocument))]
[JsonSerializable(typeof(JsonObject))]
internal sealed partial class JsonTypes : JsonSerializerContext;

/// <summary>Reads and writes JSON.</summary>
internal static class Json
{
    // A field that occurs twice is an error, because it is unclear which value the client means.
    private static readonly JsonDocumentOptions ReadOptions = new() { AllowDuplicateProperties = false };

    /// <summary>
    /// The generated types. The default encoder of .NET writes characters such as + and ü as escape sequences, so
    /// that the text can be embedded in HTML. The daemon does not do this, because people read its files. This encoder
    /// still writes emoji as escape sequences.
    /// </summary>
    public static JsonTypes Types { get; } = new(new JsonSerializerOptions(JsonTypes.Default.Options)
    {
        Encoder = JavaScriptEncoder.UnsafeRelaxedJsonEscaping,
    });

    /// <summary>
    /// Decodes a JSON object. Throws a <see cref="JsonException"/> if the text is not valid JSON, and returns
    /// null if it is a different value.
    /// </summary>
    public static JsonObject? ReadObject(ReadOnlySpan<byte> text)
    {
        CheckStrings(text);
        return JsonNode.Parse(text, documentOptions: ReadOptions) as JsonObject;
    }

    /// <summary>Writes a JSON object on one line.</summary>
    public static byte[] WriteObject(JsonObject json)
    {
        return JsonSerializer.SerializeToUtf8Bytes(json, Types.JsonObject);
    }

    /// <summary>Returns the value of a field if it is a string, and null otherwise.</summary>
    public static string? ReadString(JsonObject json, string field)
    {
        return json[field] is JsonValue value && value.TryGetValue(out string? text) ? text : null;
    }

    /// <summary>Returns the value of a field if it is a whole number, and null otherwise.</summary>
    public static long? ReadWholeNumber(JsonObject json, string field)
    {
        return json[field] is JsonValue value && value.TryGetValue(out long number) ? number : null;
    }

    /// <summary>Converts strings to a JSON array.</summary>
    public static JsonArray ToArray(IEnumerable<string> texts)
    {
        return new JsonArray([.. texts.Select(text => (JsonNode)text)]);
    }

    /// <summary>
    /// Formats a string as in JSON, with quotes and escape sequences, for an error message. Emoji are not escaped,
    /// because the user reads the message.
    /// </summary>
    public static string Quote(string text)
    {
        IEnumerable<string> characters = text.EnumerateRunes().Select(character => character.IsBmp
            ? JavaScriptEncoder.UnsafeRelaxedJsonEscaping.Encode(character.ToString())
            : character.ToString());

        return $"\"{string.Concat(characters)}\"";
    }

    // .NET would report an invalid string only when it is read, and not with a JsonException. A string is invalid if it
    // is not UTF-8, or if an escape sequence such as \ud83d is only half of a character.
    private static void CheckStrings(ReadOnlySpan<byte> text)
    {
        var reader = new Utf8JsonReader(text);

        try
        {
            while (reader.Read())
            {
                if (reader.TokenType is JsonTokenType.PropertyName or JsonTokenType.String)
                {
                    _ = reader.GetString();
                }
            }
        }
        catch (InvalidOperationException error)
        {
            throw new JsonException("a string contains invalid characters", error);
        }
    }
}
