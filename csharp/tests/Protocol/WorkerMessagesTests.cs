using System.Text.Json;
using Deribad.Protocol;

namespace Deribad.Tests.Protocol;

[TestClass]
public sealed class WorkerMessagesTests
{
    [TestMethod]
    public void The_result_of_worker_describe_is_decoded()
    {
        WorkerDescription? description = JsonSerializer.Deserialize(
            """{"worker_version": "1.4.0", "operating_system": "darwin", "architecture": "arm64"}""",
            Json.Types.WorkerDescription);

        Assert.AreEqual(
            new WorkerDescription { WorkerVersion = "1.4.0", OperatingSystem = "darwin", Architecture = "arm64" },
            description);
    }

    // TestTheRecordsSinceATime in go/internal/worker/operations_test.go sends the second JSON to the worker.
    [TestMethod]
    [DataRow(1_797_919_321_498, null, """{"after":1797919321498}""")]
    [DataRow(null, 1_797_915_060L, """{"after":null,"since_unix_seconds":1797915060}""")]
    public void The_arguments_of_sampling_next_are_encoded(long? after, long? sinceUnixSeconds, string json)
    {
        var arguments = new NextRecordsArguments { After = after, SinceUnixSeconds = sinceUnixSeconds };
        Assert.AreEqual(json, JsonSerializer.Serialize(arguments, Json.Types.NextRecordsArguments));
    }

    [TestMethod]
    public void The_result_of_alerts_evaluate_is_decoded()
    {
        AlertEvaluations? result = JsonSerializer.Deserialize(
            """{"evaluations": [{"pattern_matches": false, "pattern_could_match_with_earlier_minutes": true}]}""",
            Json.Types.AlertEvaluations);

        Assert.AreSequenceEqual(
            [new AlertEvaluation { PatternMatches = false, PatternCouldMatchWithEarlierMinutes = true }],
            result!.Evaluations);

        Assert.IsEmpty(
            JsonSerializer.Deserialize("""{"evaluations": null}""", Json.Types.AlertEvaluations)!.Evaluations);
    }

    [TestMethod]
    [DataRow("""{"place": null}""", null)]
    [DataRow("""{"place": "The problem is in your Wi-Fi connection."}""", "The problem is in your Wi-Fi connection.")]
    public void The_result_of_problem_place_is_decoded(string json, string? place)
    {
        Assert.AreEqual(place, JsonSerializer.Deserialize(json, Json.Types.ProblemPlace)!.Place);
    }
}
