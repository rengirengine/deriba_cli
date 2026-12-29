using System.Text.Json;
using System.Text.Json.Nodes;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Protocol;

[TestClass]
public sealed class ConfigurationTests
{
    private const string LoadedConfigurationJson = """
        {
          "configuration_path": "/etc/smokeping/config",
          "files": {"/etc/smokeping/config": "KioqIFRhcmdldHMgKioqCg=="},
          "warnings": [],
          "targets": [
            {
              "target_identifier": "Local.Router",
              "title": "Router",
              "host": "192.0.2.1",
              "probe_type": "ICMP",
              "ip_version": 4,
              "interval_seconds": 1,
              "route_interval_seconds": 5,
              "settings": {"packetsize": "56"},
              "probe_name": "Fast",
              "alert_names": ["someloss"],
              "additional_recipients": [
                {"recipient_kind": "email", "email_address": "oncall@example.org", "program_path": ""}
              ]
            }
          ],
          "alerts": [
            {
              "alert_name": "someloss",
              "alert_type": "loss",
              "pattern": ">0%,>0%",
              "pattern_explanation":
                "The pattern matches if the packet loss is higher than 0% in all of the latest 2 minutes.",
              "history_minutes_needed": 2,
              "recipient_list": [{"recipient_kind": "program", "email_address": "", "program_path": "/bin/true"}],
              "edge_triggered": true,
              "comment": "loss twice in a row"
            }
          ],
          "mail": {
            "sender": "deriba@example.org",
            "sendmail_program": "/usr/sbin/sendmail"
          }
        }
        """;

    [TestMethod]
    public void The_result_of_configuration_load_is_decoded()
    {
        LoadedConfiguration loaded = Decode(ConfigurationJson());
        Assert.AreEqual("/etc/smokeping/config", loaded.ConfigurationPath);
        Assert.IsEmpty(loaded.Warnings);

        // The daemon returns the files to the next worker unchanged.
        KeyValuePair<string, string> file = Assert.ContainsSingle(loaded.Files);
        Assert.AreEqual("/etc/smokeping/config", file.Key);
        Assert.AreEqual("KioqIFRhcmdldHMgKioqCg==", file.Value);

        Target target = Assert.ContainsSingle(loaded.Targets);
        Assert.AreEqual("Local.Router", target.TargetIdentifier);

        Assert.AreEqual(
            new MeasurementMethod("192.0.2.1", "ICMP", 4, new Dictionary<string, string> { ["packetsize"] = "56" }),
            target.Method);

        Assert.AreEqual("Fast", target.ProbeName);
        Assert.AreEqual(1, target.IntervalSeconds);
        Assert.AreEqual(5, target.RouteIntervalSeconds);
        Assert.AreSequenceEqual(["someloss"], target.AlertNames);
        Assert.AreSequenceEqual([EmailRecipient("oncall@example.org")], target.AdditionalRecipients);

        Alert alert = Assert.ContainsSingle(loaded.Alerts);
        Assert.AreEqual("someloss", alert.AlertName);
        Assert.AreEqual(2, alert.HistoryMinutesNeeded);
        Assert.IsTrue(alert.EdgeTriggered);
        Assert.AreSequenceEqual([ProgramRecipient("/bin/true")], alert.RecipientList);

        Assert.AreEqual(
            new MailSettings { Sender = "deriba@example.org", SendmailProgram = "/usr/sbin/sendmail" }, loaded.Mail);
    }

    // The JSON encoder of Go writes empty lists and maps as null if they were never created.
    [TestMethod]
    public void A_list_or_an_object_that_the_worker_writes_as_null_is_empty()
    {
        JsonObject json = ConfigurationJson();
        json["targets"]![0]!["settings"] = null;
        Assert.IsEmpty(Assert.ContainsSingle(Decode(json).Targets).Method.Settings);

        json["targets"] = null;
        json["files"] = null;
        LoadedConfiguration loaded = Decode(json);
        Assert.IsEmpty(loaded.Targets);
        Assert.IsEmpty(loaded.Files);
    }

    [TestMethod]
    public void The_error_of_a_malformed_result_names_the_missing_field()
    {
        JsonObject json = ConfigurationJson();
        json.Remove("targets");
        JsonException error = Assert.ThrowsExactly<JsonException>(() => Decode(json));
        Assert.Contains("'targets'", error.Message);
    }

    [TestMethod]
    [DataRow("targets", "ICMP")]
    [DataRow("mail", "none")]
    public void The_error_of_a_malformed_result_names_the_field_of_the_wrong_shape(string field, string value)
    {
        JsonObject json = ConfigurationJson();
        json[field] = value;
        JsonException error = Assert.ThrowsExactly<JsonException>(() => Decode(json));
        Assert.AreEqual($"$.{field}", error.Path);
        Assert.Contains($"$.{field}", error.Message);
    }

    [TestMethod]
    public void The_error_of_a_malformed_result_names_the_field_with_an_unknown_kind_of_recipient()
    {
        JsonObject json = ConfigurationJson();
        json["targets"]![0]!["additional_recipients"]![0]!["recipient_kind"] = "pager";
        JsonException error = Assert.ThrowsExactly<JsonException>(() => Decode(json));
        Assert.Contains("$.targets[0].additional_recipients[0].recipient_kind", error.Message);
    }

    private static JsonObject ConfigurationJson()
    {
        return JsonNode.Parse(LoadedConfigurationJson)!.AsObject();
    }

    private static LoadedConfiguration Decode(JsonObject json)
    {
        return json.Deserialize(Json.Types.LoadedConfiguration)!;
    }
}
