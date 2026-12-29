using Deribad.Events;
using Deribad.Tests.Support;

namespace Deribad.Tests.Events;

[TestClass]
public sealed class EventLogFileTests : DirectoryTest
{
    [TestMethod]
    public void The_latest_event_is_read_from_the_rotated_log_when_the_log_is_new()
    {
        string path = PathOf("events.jsonl");
        Assert.IsNull(EventLogFile.LatestEventIn(path));

        File.WriteAllText(
            EventLogFile.RotatedPathOf(path), """{"event_kind":"daemon_stopped","description":"Stopped."}""" + "\n");

        Assert.AreEqual("daemon_stopped", LatestKindIn(path));
        File.WriteAllText(path, "");
        Assert.AreEqual("daemon_stopped", LatestKindIn(path));

        File.WriteAllText(path, """
            not JSON
            {"event_kind":"alert_cleared","description":"Cleared."}
            [1, 2]

            """);

        Assert.AreEqual("alert_cleared", LatestKindIn(path));
    }

    private static string? LatestKindIn(string path)
    {
        return (string?)EventLogFile.LatestEventIn(path)?["event_kind"];
    }
}
