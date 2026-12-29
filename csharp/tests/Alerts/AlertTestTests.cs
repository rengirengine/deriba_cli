using Deribad.Alerts;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Alerts;

// AlertServiceTests.cs tests which recipients the test notifications have.
[TestClass]
public sealed class AlertTestTests
{
    [TestMethod]
    [DataRow("The configuration file does not define any alerts")]
    [DataRow("The only available alert is \"down\"", "down")]
    [DataRow("The available alerts are \"down\" and \"packetloss\"", "down", "packetloss")]
    [DataRow("The available alerts are \"down\", \"packetloss\" and \"latency\"", "down", "packetloss", "latency")]
    public void The_error_message_about_an_unknown_alert_names_the_alerts_of_the_configuration(
        string availableAlerts, params string[] alertNames)
    {
        RequestRefusedException refusal = Assert.ThrowsExactly<RequestRefusedException>(
            () => AlertTest.ChooseRecipients([.. alertNames.Select(Alert)], [], "dwn"));

        Assert.AreEqual($"unknown alert \"dwn\". {availableAlerts}", refusal.Message);
        Assert.AreEqual(404, refusal.Status);
    }
}
