using System.Text.Json.Nodes;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Protocol;

[TestClass]
public sealed class WorkerErrorsTests : WorkerTestBase
{
    [TestMethod]
    public async Task A_malformed_result_becomes_an_error_that_names_the_operation_and_the_field()
    {
        var withoutRecords = new JsonObject { ["records_are_missing"] = false, ["problem"] = null };
        WorkerException error = await RequestNextRecordsAsync(InventedWorker.Result(withoutRecords));
        Assert.AreEqual(WorkerException.MalformedResult, error.Kind);
        Assert.StartsWith(
            "the process that sends the pings returned an invalid result for the request sampling.next: ",
            error.Message);
        Assert.Contains("'records'", error.Message);
    }

    [TestMethod]
    public async Task An_error_of_the_worker_is_passed_through()
    {
        WorkerException error =
            await RequestNextRecordsAsync(InventedWorker.Refusal("the worker does not measure anything"));

        Assert.AreEqual("refused", error.Kind);
        Assert.AreEqual("the worker does not measure anything", error.Message);
    }

    /// <summary>Requests the next records from a worker with this answer and returns the error.</summary>
    private async Task<WorkerException> RequestNextRecordsAsync(JsonObject answer)
    {
        Program.Answers("sampling.next", answer);
        Worker worker = await StartAsync();
        await worker.WaitUntilMeasuringAsync();
        var requests = new WorkerRequests(worker);
        return await Assert.ThrowsExactlyAsync<WorkerException>(() => requests.NextRecordsAsync(null, Waiting.Limit));
    }
}
