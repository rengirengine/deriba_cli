using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization.Metadata;
using Deribad.Protocol;
using Deribad.Services;

namespace Deribad.Tests.Support;

/// <summary>
/// The program in tests/InventedWorker, which replaces the Go worker. A test defines its answers. Requests without an
/// answer of the test receive the usual one. The integration tests use the real worker.
/// </summary>
/// <param name="directory">The directory of the test, in which the files of the program are written.</param>
internal sealed class InventedWorker(string directory)
{
    private readonly JsonObject answers = new()
    {
        ["worker.describe"] = Always(Result(new JsonObject
        {
            ["worker_version"] = "test",
            ["operating_system"] = "test",
            ["architecture"] = "test",
        })),
        ["configuration.load"] = Always(Loaded("the first content")),
        ["sampling.stop"] = Always(Result(new JsonObject())),
    };

    /// <summary>An answer that never arrives.</summary>
    public static JsonObject Silence => [];

    private string RequestsPath => Path.Combine(directory, "requests");

    /// <summary>Returns the answer to a successful request.</summary>
    public static JsonObject Result(JsonNode result)
    {
        return new JsonObject { ["result"] = result };
    }

    /// <summary>Returns the answer to a request that the worker refuses.</summary>
    public static JsonObject Refusal(string message)
    {
        return new JsonObject { ["refusal"] = message };
    }

    /// <summary>Returns an answer with which the program exits.</summary>
    public static JsonObject Exit(int exitStatus)
    {
        return new JsonObject { ["exit_status"] = exitStatus };
    }

    /// <summary>
    /// Returns the answer to <c>configuration.load</c> for the file /test/config with the given content.
    /// </summary>
    public static JsonObject Loaded(string content)
    {
        return Result(new JsonObject
        {
            ["configuration_path"] = "/test/config",
            ["files"] = new JsonObject { ["/test/config"] = content },
            ["warnings"] = new JsonArray(),
            ["targets"] = new JsonArray(),
            ["alerts"] = new JsonArray(),
            ["mail"] = new JsonObject { ["sender"] = "", ["sendmail_program"] = "" },
        });
    }

    /// <summary>Returns the answer with a pause before it.</summary>
    public static JsonObject After(int milliseconds, JsonObject answer)
    {
        answer["delay_milliseconds"] = milliseconds;
        return answer;
    }

    /// <summary>Returns the answer with a wait before it. The answer is sent when the test creates the file.</summary>
    public static JsonObject WhenFileExists(string path, JsonObject answer)
    {
        answer["waits_for_file"] = path;
        return answer;
    }

    /// <summary>
    /// Sets the answers to an operation. Each worker uses them in this order and repeats the last one.
    /// </summary>
    public InventedWorker Answers(string operation, params JsonNode[] answersInOrder)
    {
        answers[operation] = new JsonArray(answersInOrder);
        return this;
    }

    /// <summary>
    /// Sets the answer to each reload. The first <c>configuration.load</c> of each worker has the usual answer.
    /// </summary>
    public InventedWorker AnswersReload(JsonObject answer)
    {
        return Answers("configuration.load", Loaded("the first content"), answer);
    }

    /// <summary>Writes the program with its answers and returns its path.</summary>
    /// <param name="shellCommands">
    /// Commands that run before the program starts. The variable <c>$starts</c> contains the number of starts,
    /// including the current one.
    /// </param>
    public string Write(string name = "invented_worker", string shellCommands = "")
    {
        string answersPath = Path.Combine(directory, name + ".json");
        string path = Path.Combine(directory, name);
        string executable = Path.Combine(AppContext.BaseDirectory, "InventedWorker");
        File.WriteAllText(answersPath, answers.ToJsonString());

        File.WriteAllText(path, $"""
            #!/bin/sh
            echo start >> "{path}-starts"
            starts=$(wc -l < "{path}-starts")
            {shellCommands}
            exec "{executable}" "{answersPath}" "{RequestsPath}"
            """);

        File.SetUnixFileMode(path, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute);
        return path;
    }

    /// <summary>Returns how often the program has started.</summary>
    public int CountStarts(string name = "invented_worker")
    {
        return File.ReadLines(Path.Combine(directory, name + "-starts")).Count();
    }

    /// <summary>Returns the requests that all workers in this directory have received.</summary>
    public IReadOnlyList<JsonNode> ReceivedRequests()
    {
        return File.Exists(RequestsPath)
            ? [.. File.ReadAllLines(RequestsPath).Select(line => JsonNode.Parse(line)!)]
            : [];
    }

    /// <summary>Returns the operations of the received requests.</summary>
    public IReadOnlyList<string> ReceivedOperations()
    {
        return [.. ReceivedRequests().Select(request => request["operation"]!.GetValue<string>())];
    }

    /// <summary>
    /// Returns the content of /test/config in the latest <c>configuration.load</c> request, or null if the request
    /// had no files.
    /// </summary>
    public string? LatestLoadedContent()
    {
        JsonNode load = ReceivedRequests()
            .Last(request => request["operation"]!.GetValue<string>() == "configuration.load");

        return load["arguments"]!["files"]?["/test/config"]!.GetValue<string>();
    }

    private static JsonArray Always(JsonNode answer)
    {
        return [answer];
    }
}

/// <summary>Requests and checks that the tests of <see cref="Worker"/> have in common.</summary>
internal static class WorkerExtensions
{
    /// <summary>
    /// Waits until a worker other than the previous one is measuring. Returns its process ID.
    /// </summary>
    public static async Task<int> WaitUntilMeasuringAsync(this Worker worker, int previousProcessId = 0)
    {
        await Waiting.UntilAsync(() =>
            worker.Problem is null && worker.ProcessId is { } processId && processId != previousProcessId);

        return worker.ProcessId!.Value;
    }

    public static Task<LoadedConfiguration> WaitForConfigurationAsync(this Worker worker)
    {
        return worker.WaitForConfigurationAsync(Waiting.Limit, CancellationToken.None);
    }

    /// <summary>Sends a request with any operation and returns the result as JSON.</summary>
    public static async Task<string> RequestAsync(
        this Worker worker, string operation, int timeoutMilliseconds = 20_000, string text = "")
    {
        JsonElement result = await worker.RequestAsync(
            operation,
            text,
            (JsonTypeInfo<string>)JsonSerializerOptions.Default.GetTypeInfo(typeof(string)),
            (JsonTypeInfo<JsonElement>)JsonSerializerOptions.Default.GetTypeInfo(typeof(JsonElement)),
            TimeSpan.FromMilliseconds(timeoutMilliseconds));

        return result.GetRawText();
    }

    /// <summary>Stops the service as the supervisor does.</summary>
    public static async Task StopAsync(this Service service)
    {
        using var limit = new CancellationTokenSource(service.StopLimit);
        await service.StopAsync(limit.Token);
        Assert.IsTrue(service.ExecuteTask!.IsCompleted, "the service did not stop in time");
    }
}
