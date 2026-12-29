using System.Text.Json.Nodes;

namespace Deribad.Tests.Measuring;

/// <summary>Compares JSON by content. The order of the fields in an object does not matter.</summary>
internal static class JsonAssert
{
    public static void AreEqual(JsonNode? expected, JsonNode? actual)
    {
        Assert.IsTrue(JsonNode.DeepEquals(expected, actual), $"expected: {expected}\nactual: {actual}");
    }
}
