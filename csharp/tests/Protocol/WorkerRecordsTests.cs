using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Protocol;
using Deribad.Tests.Measuring;
using Deribad.Tests.Support;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Protocol;

/// <summary>
/// Decodes results of <c>sampling.next</c>. The records are the examples in wiki/json.md. The Go tests check that the
/// worker writes the same format.
/// </summary>
[TestClass]
public sealed class WorkerRecordsTests
{
    [TestMethod]
    public void A_minute_contains_its_numbers()
    {
        MinuteRecord minute = DecodeMinute(DocumentedMinute());
        Assert.AreEqual(1_797_919_260, minute.StartUnixSeconds);
        Assert.AreEqual(1_797_919_320, minute.EndUnixSeconds);

        var expected = new TargetMinute
        {
            TargetIdentifier = "Office.VPN",
            Address = "10.20.0.5",
            Sent = 60,
            Lost = 3,
            NotSent = 0,
            MeasuredSeconds = 60,
            LossPercent = 5,
            Reason = "no_answer",
            MedianMilliseconds = 14.1,
            JitterMilliseconds = 0.8,
            FastestMilliseconds = 12.9,
            SlowestMilliseconds = 31.2,
            Message = null,
        };

        Assert.AreSequenceEqual([expected], minute.Targets);
    }

    [TestMethod]
    public void A_minute_contains_its_link()
    {
        Link link = DecodeMinute(DocumentedMinute()).Link!;
        Assert.AreEqual("en0", link.InterfaceName);
        Assert.IsEmpty(link.TunnelInterfaceNames);
        Assert.AreEqual(420_000, link.ReceivedBitsPerSecond);
        Assert.AreEqual("Home", link.Wifi!.NetworkName);
        Assert.AreEqual("aa:bb:cc:dd:ee:ff", link.Wifi.AccessPoint);
        Assert.AreEqual(36, link.Wifi.Channel);
        Assert.AreEqual(-58, link.Wifi.SignalDbm);

        JsonNode withoutLink = DocumentedMinute();
        withoutLink["link"] = null;
        Assert.IsNull(DecodeMinute(withoutLink).Link);
    }

    // GET /v1/status uses the same field names for the link.
    [TestMethod]
    public void The_link_of_a_minute_is_written_with_the_same_fields()
    {
        JsonNode minute = DocumentedMinute();
        JsonAssert.AreEqual(minute["link"], Encode(DecodeMinute(minute).Link!));

        minute["link"]!["wifi"] = null;
        Link wired = DecodeMinute(minute).Link!;
        Assert.IsNull(wired.Wifi);
        JsonAssert.AreEqual(minute["link"], Encode(wired));
    }

    [TestMethod]
    public void The_result_contains_the_other_records_that_the_recorder_uses()
    {
        WorkerRecord[] records =
            [.. Decode([.. Documentation.ReadJson("json.md", "### The other records")]).UsedRecords];

        // A file_started record repeats the targets and the network.
        Assert.HasCount(6, records);

        var pause = Assert.IsInstanceOfType<PauseRecord>(records[0]);
        Assert.AreEqual("sleep", pause.Cause);
        Assert.AreEqual(1_797_919_512.48, pause.StartedUnixSeconds);
        Assert.AreEqual(1_797_923_100.21, pause.EndedUnixSeconds);

        var clockSetBack = Assert.IsInstanceOfType<ClockSetBackRecord>(records[1]);
        Assert.AreEqual(1_797_919_505.31, clockSetBack.ToUnixSeconds);

        AssertDocumentedNetwork(1_797_923_101.3, records[2]);
        AssertDocumentedTargets(1_797_923_400.02, records[3]);
        AssertDocumentedTargets(1_797_919_200.2, records[4]);
        AssertDocumentedNetwork(1_797_919_200.2, records[5]);
    }

    [TestMethod]
    public void The_records_that_the_recorder_does_not_use_count_only_for_the_number_of_the_last_record()
    {
        JsonNode silence = Assert.ContainsSingle(Documentation.ReadJson("json.md", "### Silences"));
        JsonNode route = Assert.ContainsSingle(Documentation.ReadJson("json.md", "### Routes"));
        var unknown = new JsonObject { ["record_number"] = 4, ["kind"] = "invented_later" };

        NextRecords nextRecords = Decode(silence, route, unknown);
        Assert.IsEmpty(nextRecords.UsedRecords);
        Assert.AreEqual(4, nextRecords.LastRecordNumber);
        Assert.IsFalse(nextRecords.RecordsAreMissing);
        Assert.IsNull(nextRecords.Problem);
    }

    [TestMethod]
    public void The_network_is_missing_when_the_recorder_has_just_started_for_the_first_time()
    {
        var started = new JsonObject
        {
            ["record_number"] = 1,
            ["kind"] = "file_started",
            ["unix_seconds"] = 5,
            ["targets"] = new JsonArray(),
            ["network"] = null,
        };

        var targets = Assert.IsInstanceOfType<TargetsRecord>(Assert.ContainsSingle(Decode(started).UsedRecords));
        Assert.AreEqual(5, targets.UnixSeconds);
        Assert.IsEmpty(targets.Targets);
    }

    [TestMethod]
    public void The_result_can_be_empty_and_can_contain_a_problem()
    {
        var json = new JsonObject
        {
            ["records"] = null,
            ["records_are_missing"] = true,
            ["problem"] = "no space left on device",
        };

        NextRecords nextRecords = json.Deserialize(Json.Types.NextRecords)!;
        Assert.IsEmpty(nextRecords.Records);
        Assert.IsEmpty(nextRecords.UsedRecords);
        Assert.IsNull(nextRecords.LastRecordNumber);
        Assert.IsTrue(nextRecords.RecordsAreMissing);
        Assert.AreEqual("no space left on device", nextRecords.Problem);
    }

    [TestMethod]
    public void The_error_of_a_malformed_record_names_the_missing_field()
    {
        JsonNode minute = DocumentedMinute();
        minute["link"]!.AsObject().Remove("wifi");
        JsonException error = Assert.ThrowsExactly<JsonException>(() => Decode(minute));
        Assert.Contains("'wifi'", error.Message);
    }

    // The daemon calculates with these numbers.
    [TestMethod]
    [DataRow("start_unix_seconds", "\"10:00\"")]
    [DataRow("start_unix_seconds", "null")]
    [DataRow("targets[0].measured_seconds", "null")]
    [DataRow("targets[0].loss_percent", "\"much\"")]
    [DataRow("link.wifi.signal_dbm", "[]")]
    public void The_error_of_a_malformed_record_names_the_field_without_a_number(string path, string invalidValue)
    {
        JsonNode minute = DocumentedMinute();
        string field = path.Split('.')[^1];

        JsonNode parent = path switch
        {
            _ when path.StartsWith("targets[0].", StringComparison.Ordinal) => minute["targets"]![0]!,
            _ when path.StartsWith("link.wifi.", StringComparison.Ordinal) => minute["link"]!["wifi"]!,
            _ => minute,
        };

        Assert.IsNotNull(parent[field]);
        parent[field] = JsonNode.Parse(invalidValue);
        JsonException error = Assert.ThrowsExactly<JsonException>(() => Decode(minute));
        Assert.AreEqual($"$.records[0].{path}", error.Path);
        Assert.Contains($"$.records[0].{path}", error.Message);
    }

    [TestMethod]
    public void The_packet_loss_of_a_target_can_be_unknown()
    {
        JsonNode minute = DocumentedMinute();
        minute["targets"]![0]!["loss_percent"] = null;
        Assert.IsNull(Assert.ContainsSingle(DecodeMinute(minute).Targets).LossPercent);
    }

    private static void AssertDocumentedNetwork(double unixSeconds, WorkerRecord record)
    {
        var network = Assert.IsInstanceOfType<NetworkRecord>(record);
        Assert.AreEqual(unixSeconds, network.UnixSeconds);
        Assert.AreEqual(Network("IPv4 through en0 from 192.168.1.23 with the gateway 192.168.1.1"), network.Network);
    }

    private static void AssertDocumentedTargets(double unixSeconds, WorkerRecord record)
    {
        var targets = Assert.IsInstanceOfType<TargetsRecord>(record);
        Assert.AreEqual(unixSeconds, targets.UnixSeconds);
        MeasuredTarget target = Assert.ContainsSingle(targets.Targets);
        Assert.AreEqual("Office.VPN", target.TargetIdentifier);
        var settings = new Dictionary<string, string> { ["packetsize"] = "56", ["tos"] = "0" };
        Assert.AreEqual(new MeasurementMethod("vpn.example.com", "Traceroute", 4, settings), target.Method);
    }

    private static JsonNode DocumentedMinute()
    {
        return Assert.ContainsSingle(Documentation.ReadJson("json.md", "### Minutes"));
    }

    private static NextRecords Decode(params JsonNode[] records)
    {
        var json = new JsonObject
        {
            ["records"] = new JsonArray([.. records.Select(record => record.DeepClone())]),
            ["records_are_missing"] = false,
            ["problem"] = null,
        };

        return json.Deserialize(Json.Types.NextRecords)!;
    }

    private static MinuteRecord DecodeMinute(JsonNode minute)
    {
        return Assert.IsInstanceOfType<MinuteRecord>(Assert.ContainsSingle(Decode(minute).UsedRecords));
    }

    private static JsonNode? Encode(Link link)
    {
        return JsonSerializer.SerializeToNode(link, Json.Types.Link);
    }
}
