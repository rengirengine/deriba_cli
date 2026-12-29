using System.Buffers.Binary;
using System.Diagnostics;
using System.Text.Json;
using System.Text.Json.Nodes;

// This program replaces the Go worker in the tests of the daemon. It implements the protocol of the worker
// (wiki/developers/protocol.md), appends each request to a file, and sends the responses that the test has written to
// the answers file.
//
// Usage: InventedWorker ANSWERS_FILE REQUESTS_FILE
//
// The answers file contains an object with a list of answers for each operation. The program uses the first answer for
// the first request with this operation, and so on. The last answer is repeated. Each answer can have these fields:
//   delay_milliseconds  the pause before the answer
//   waits_for_file      the path of a file; the program waits until it exists, and exits after a minute without it
//   writes_file         the path of a file that the program creates after the pause
//   exit_status         the program exits with this status instead of answering
//   result              the result of a successful request
//   refusal             the message of a refused request
// The program does not respond if the answer has none of the last three fields, or if the operation has no answers.

JsonObject answers = JsonNode.Parse(File.ReadAllText(args[0]))!.AsObject();
string requestsPath = args[1];
var answerCounts = new Dictionary<string, int>();
using Stream input = Console.OpenStandardInput();
using Stream output = Console.OpenStandardOutput();
byte[] lengthPrefix = new byte[sizeof(uint)];

while (input.ReadAtLeast(lengthPrefix, lengthPrefix.Length, throwOnEndOfStream: false) == lengthPrefix.Length)
{
    byte[] message = new byte[BinaryPrimitives.ReadUInt32BigEndian(lengthPrefix)];
    input.ReadExactly(message);
    File.AppendAllBytes(requestsPath, [.. message, (byte)'\n']);

    JsonNode request = JsonNode.Parse(message)!;
    string operation = request["operation"]!.GetValue<string>();

    if (NextAnswer(operation) is not { } answer)
    {
        continue;
    }

    Thread.Sleep(answer["delay_milliseconds"]?.GetValue<int>() ?? 0);

    if (answer["waits_for_file"] is { } awaitedPath && !WaitForFile(awaitedPath.GetValue<string>()))
    {
        return 1;
    }

    if (answer["writes_file"] is { } path)
    {
        File.WriteAllText(path.GetValue<string>(), "");
    }

    if (answer["exit_status"] is { } exitStatus)
    {
        return exitStatus.GetValue<int>();
    }

    var response = new JsonObject { ["request_id"] = request["request_id"]!.DeepClone() };

    if (answer["result"] is { } result)
    {
        response["succeeded"] = true;
        response["result"] = result.DeepClone();
    }
    else if (answer["refusal"] is { } refusal)
    {
        response["succeeded"] = false;
        response["error"] = new JsonObject { ["kind"] = "refused", ["message"] = refusal.DeepClone() };
    }
    else
    {
        continue;
    }

    byte[] json = JsonSerializer.SerializeToUtf8Bytes(response);
    BinaryPrimitives.WriteUInt32BigEndian(lengthPrefix, (uint)json.Length);
    output.Write(lengthPrefix);
    output.Write(json);
}

return 0;

// The limit ends the program if the test ended before it created the file.
static bool WaitForFile(string path)
{
    var waitingTime = Stopwatch.StartNew();

    while (!File.Exists(path) && waitingTime.Elapsed < TimeSpan.FromMinutes(1))
    {
        Thread.Sleep(10);
    }

    return File.Exists(path);
}

JsonNode? NextAnswer(string operation)
{
    if (answers[operation] is not JsonArray { Count: > 0 } answersOfOperation)
    {
        return null;
    }

    int count = answerCounts.GetValueOrDefault(operation);
    answerCounts[operation] = count + 1;
    return answersOfOperation[Math.Min(count, answersOfOperation.Count - 1)];
}
