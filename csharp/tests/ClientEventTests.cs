using System.Text;
using System.Text.Json.Nodes;
using Deribad.Events;
using Microsoft.AspNetCore.Http;

namespace Deribad.Tests;

[TestClass]
public sealed class ClientEventTests
{
    private const string UnknownKind = """
        event_kind must have one of the values "load_test", "note" and "repair"
        """;

    private const string InvalidValue =
        "must be a number, a boolean, null or a string of at most 500 characters without control characters";

    [TestMethod]
    public void A_note_is_accepted_with_a_trimmed_description_and_without_details()
    {
        Assert.AreSequenceEqual(["load_test", "note", "repair"], ClientEvent.Kinds);
        RecorderEvent note = Read("""{"event_kind": "note", "description": "  Moved the router.  "}""");
        Assert.AreEqual("note", note.Kind);
        Assert.AreEqual("Moved the router.", note.Description);
        Assert.IsEmpty(note.Details!);
    }

    [TestMethod]
    public void A_load_test_is_accepted_with_its_details()
    {
        const string Details =
            """{"started_at_unix_seconds":1700000000,"interface_name":"en0","responsiveness":432.5,""" +
            """ "completed":true,"error_message":null}""";

        RecorderEvent loadTest = Read(
            $$"""{"event_kind": "load_test", "description": "A load test ran.", "details": {{Details}}}""");

        Assert.AreEqual("load_test", loadTest.Kind);
        Assert.AreEqual("A load test ran.", loadTest.Description);
        Assert.IsTrue(JsonNode.DeepEquals(JsonNode.Parse(Details), loadTest.Details));
    }

    [TestMethod]
    public void The_description_has_at_most_500_characters()
    {
        string longest = new('é', 500);
        Assert.AreEqual(longest, Read(Note(longest)).Description);
        Assert.AreEqual("description must not be longer than 500 characters", ReadRefusal(Note(longest + "é")));
    }

    [TestMethod]
    [DataRow("", "the request body is not valid JSON (")]
    [DataRow("[]", "the request body must be a JSON object with the fields event_kind and description")]
    [DataRow("""{"description": "x"}""", UnknownKind)]
    [DataRow("""{"event_kind": "alert_raised", "description": "x"}""", UnknownKind)]
    [DataRow("""{"event_kind": 3, "description": "x"}""", UnknownKind)]
    [DataRow("""{"event_kind": "note"}""", "description must be a string")]
    [DataRow("""{"event_kind": "note", "description": 7}""", "description must be a string")]
    [DataRow("""{"event_kind": "note", "description": "   "}""", "description must not be empty")]
    [DataRow(
        """{"event_kind": "note", "description": "two\nlines"}""",
        "description must be one line without control characters")]
    [DataRow(
        """{"event_kind": "note", "description": "x", "kind": "y"}""",
        """
        the request body contains the unknown field "kind". The available fields are event_kind, description and details
        """)]
    [DataRow("""{"event_kind": "note", "description": "x", "details": []}""", "details must be a JSON object")]
    public void A_body_that_is_not_an_event_of_a_client_is_refused_with_a_sentence(string body, string expectedMessage)
    {
        Assert.StartsWith(expectedMessage, ReadRefusal(body));
    }

    [TestMethod]
    [DataRow("event_kind", "\"alert_raised\"")]
    [DataRow("occurred_at_unix_seconds", "1")]
    [DataRow("event_number", "1")]
    [DataRow("follows_event_number", "1")]
    public void Details_must_not_contain_the_fields_that_the_recorder_sets(string name, string value)
    {
        Assert.AreEqual(
            $"details must not contain {name}, because the recorder sets this field itself",
            ReadRefusal(NoteWithDetail(name, value)));
    }

    [TestMethod]
    public void The_names_and_the_values_of_details_are_limited()
    {
        Assert.AreEqual(
            "the name of the detail \"Room\" must consist of at most 64 lowercase letters, digits and underscores, " +
            "and begin with a letter",
            ReadRefusal(NoteWithDetail("Room", "\"a\"")));

        Assert.AreEqual($"the detail rooms {InvalidValue}", ReadRefusal(NoteWithDetail("rooms", "[\"a\"]")));
        Assert.AreEqual($"the detail room {InvalidValue}", ReadRefusal(NoteWithDetail("room", "{\"name\": \"a\"}")));
    }

    [TestMethod]
    public void An_event_has_at_most_16_details()
    {
        IEnumerable<string> details = Enumerable.Range(1, 17).Select(number => $"\"detail_{number}\": {number}");
        string body = Note("x", $"{{{string.Join(", ", details)}}}");
        Assert.AreEqual("details must not have more than 16 fields", ReadRefusal(body));
    }

    // .NET reports an invalid escape sequence only when it reads the text.
    [TestMethod]
    [DataRow("""{"event_kind": "note", "description": "\ud83d"}""")]
    [DataRow("""{"event_kind": "note", "description": "x", "details": {"room": "\ud83d"}}""")]
    [DataRow("""{"event_kind": "note", "description": "x", "details": {"\ud83d": 1}}""")]
    public void Half_of_a_character_is_refused(string body)
    {
        Assert.StartsWith("the request body is not valid JSON (", ReadRefusal(body));
    }

    private static string Note(string description, string details = "{}")
    {
        return $$"""{"event_kind": "note", "description": "{{description}}", "details": {{details}} }""";
    }

    private static string NoteWithDetail(string name, string value)
    {
        return Note("x", $$"""{"{{name}}": {{value}}}""");
    }

    private static RecorderEvent Read(string body)
    {
        return ClientEvent.FromRequestBody(Encoding.UTF8.GetBytes(body));
    }

    private static string ReadRefusal(string body)
    {
        RequestRefusedException refusal = Assert.ThrowsExactly<RequestRefusedException>(() => Read(body));
        Assert.AreEqual(StatusCodes.Status400BadRequest, refusal.Status);
        return refusal.Message;
    }
}
