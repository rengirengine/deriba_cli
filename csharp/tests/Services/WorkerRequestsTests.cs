using System.Text.Json.Nodes;
using Deribad.Alerts;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class WorkerRequestsTests : WorkerTestBase
{
    [TestMethod]
    public async Task The_place_of_the_problem_is_a_sentence()
    {
        Program.Answers(
            "problem.place", InventedWorker.Result(new JsonObject { ["place"] = "The problem is in your Wi-Fi connection." }));

        WorkerRequests requests = await StartRequestsAsync();
        Assert.AreEqual("The problem is in your Wi-Fi connection.", await requests.PlaceOfProblemAsync());
    }

    // The worker exits if a request is longer than 64 MiB. 20,000 minutes require less than 3 MiB.
    [TestMethod]
    public async Task Evaluations_with_many_minutes_need_several_requests()
    {
        Program.Answers("alerts.evaluate", Matches(false, true), Matches(false), Matches(true), Matches(true));
        WorkerRequests requests = await StartRequestsAsync();

        IReadOnlyList<PatternOutcome> outcomes = await requests.EvaluateAlertsAsync(
        [
            Evaluation("a", 12_000),
            Evaluation("m1", 8_000),
            Evaluation("b", 1),
            Evaluation("m2", 50_000),
            Evaluation("m3", 2),
        ]);

        Assert.AreSequenceEqual(
            [
                PatternOutcome.DoesNotMatch,
                PatternOutcome.Matches,
                PatternOutcome.DoesNotMatch,
                PatternOutcome.Matches,
                PatternOutcome.Matches,
            ],
            outcomes);

        Assert.AreSequenceEqual(["a,m1", "b", "m2", "m3"], RequestedAlertNames());
    }

    [TestMethod]
    public async Task An_error_ends_the_evaluation()
    {
        Program.Answers("alerts.evaluate", Matches(false), InventedWorker.Refusal("the alert is unknown"));
        WorkerRequests requests = await StartRequestsAsync();

        WorkerException error = await Assert.ThrowsExactlyAsync<WorkerException>(() => requests.EvaluateAlertsAsync(
            [Evaluation("a", 20_000), Evaluation("unknown", 20_000), Evaluation("b", 20_000)]));

        Assert.AreEqual("the alert is unknown", error.Message);
        Assert.AreSequenceEqual(["a", "unknown"], RequestedAlertNames());
    }

    private static JsonObject Matches(params bool[] outcomes)
    {
        JsonNode[] evaluations =
        [
            .. outcomes.Select(matches => new JsonObject
            {
                ["pattern_matches"] = matches,
                ["pattern_could_match_with_earlier_minutes"] = matches,
            }),
        ];

        return InventedWorker.Result(new JsonObject { ["evaluations"] = new JsonArray(evaluations) });
    }

    private static RequestedEvaluation Evaluation(string alertName, int minuteCount)
    {
        var minute = new HistoryMinute
        {
            StartUnixSeconds = TestData.MinuteStart(0),
            MeasuredSeconds = 60,
            Sent = 60,
            Lost = 0,
            NotSent = 0,
            LossPercent = 0,
            MedianMilliseconds = 12.5,
        };

        return new RequestedEvaluation
        {
            AlertName = alertName,
            Minutes = [.. Enumerable.Repeat(minute, minuteCount)],
            CompleteSinceStart = true,
        };
    }

    private async Task<WorkerRequests> StartRequestsAsync()
    {
        Worker worker = await StartAsync();
        await worker.WaitUntilMeasuringAsync();
        return new WorkerRequests(worker);
    }

    // Returns the names in each request, joined with commas.
    private IEnumerable<string> RequestedAlertNames()
    {
        return Program.ReceivedRequests()
            .Where(request => request["operation"]!.GetValue<string>() == "alerts.evaluate")
            .Select(request => string.Join(
                ',', request["arguments"]!["evaluations"]!.AsArray().Select(one => one!["alert_name"])));
    }
}
