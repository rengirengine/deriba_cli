using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;

namespace Deribad.Tests;

[TestClass]
public sealed class JsonTests
{
    [TestMethod]
    public void Null_is_JSON_null_in_both_directions()
    {
        const string AllNull = """{"a":null,"b":[1,null,{"c":null}]}""";
        JsonObject json = Read(AllNull)!;
        Assert.IsTrue(json.ContainsKey("a"));
        Assert.IsNull(json["a"]);
        Assert.IsNull(json["b"]![1]);
        Assert.IsNull(json["b"]![2]!["c"]);
        Assert.AreEqual(AllNull, Write(json));
        Assert.AreEqual("""{"a":null}""", Write(new JsonObject { ["a"] = null }));
    }

    [TestMethod]
    public void Numbers_survive_a_round_trip()
    {
        JsonObject json = Read(Write(new JsonObject { ["x"] = 12.5, ["n"] = 300, ["tiny"] = 1.0e-6 }))!;
        Assert.AreEqual(12.5, json["x"]!.GetValue<double>());
        Assert.AreEqual(300, Json.ReadWholeNumber(json, "n"));
        Assert.AreEqual(1.0e-6, json["tiny"]!.GetValue<double>());
    }

    [TestMethod]
    [DataRow("")]
    [DataRow("{")]
    [DataRow("{x}")]
    [DataRow("""{"a":1,"a":2}""")]
    [DataRow("""{"a":"\ud83d"}""")]
    [DataRow("""{"\ud83d":1}""")]
    public void Invalid_JSON_is_refused(string text)
    {
        Assert.Throws<JsonException>(() => Read(text));
    }

    [TestMethod]
    public void Bytes_that_are_not_valid_UTF_8_are_refused_as_invalid_JSON()
    {
        Assert.Throws<JsonException>(() => Json.ReadObject([255]));
        Assert.Throws<JsonException>(() => Json.ReadObject([.. "{\"a\":\""u8, 0xFC, .. "\"}"u8]));
    }

    [TestMethod]
    public void A_value_other_than_an_object_is_null()
    {
        Assert.IsNull(Read("[]"));
        Assert.IsNull(Read("null"));
    }

    // An invalid text must not end the event log service. A string of .NET can contain half of a surrogate pair.
    [TestMethod]
    public void Text_that_is_not_valid_Unicode_is_replaced_and_other_text_has_no_escape_sequences()
    {
        JsonObject json = Read(Write(new JsonObject
        {
            ["text"] = "Zeit\uD83Dberschreitung",
            ["list"] = new JsonArray("\uDC69\uD83D"),
        }))!;

        Assert.AreEqual("Zeit\uFFFDberschreitung", Json.ReadString(json, "text"));
        Assert.AreEqual("\uFFFD\uFFFD", json["list"]![0]!.GetValue<string>());

        Assert.AreEqual(
            """{"text":"Zeitüberschreitung + 1"}""", Write(new JsonObject { ["text"] = "Zeitüberschreitung + 1" }));
    }

    [TestMethod]
    public void A_quoted_text_in_a_message_escapes_control_characters_but_not_emoji()
    {
        Assert.AreEqual("\"Büro 😀 \\\"1\\\"\\n\"", Json.Quote("Büro 😀 \"1\"\n"));
    }

    [TestMethod]
    public void A_field_of_another_type_is_read_as_null()
    {
        JsonObject json = Read("""{"number":1.5,"text":"5","nothing":null}""")!;
        Assert.AreEqual("5", Json.ReadString(json, "text"));
        Assert.IsNull(Json.ReadString(json, "number"));
        Assert.IsNull(Json.ReadString(json, "nothing"));
        Assert.IsNull(Json.ReadString(json, "missing"));
        Assert.IsNull(Json.ReadWholeNumber(json, "number"));
        Assert.IsNull(Json.ReadWholeNumber(json, "text"));
        Assert.IsNull(Json.ReadWholeNumber(json, "missing"));
    }

    private static JsonObject? Read(string text)
    {
        return Json.ReadObject(Encoding.UTF8.GetBytes(text));
    }

    private static string Write(JsonObject json)
    {
        return Encoding.UTF8.GetString(Json.WriteObject(json));
    }
}
