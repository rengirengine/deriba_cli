using System.Text;
using Deribad.Api;

namespace Deribad.Tests.Api;

[TestClass]
public sealed class ApiEndpointsTests
{
    [TestMethod]
    [DataRow("", null)]
    [DataRow(" \r\n", null)]
    [DataRow("{}", null)]
    [DataRow("""{"alert_name": "down"}""", "down")]
    public void The_body_of_an_alert_test_selects_one_alert_or_all_of_them(string requestBody, string? alertName)
    {
        Assert.AreEqual(alertName, ApiEndpoints.ReadAlertName(Encoding.UTF8.GetBytes(requestBody)));
    }

    [TestMethod]
    [DataRow("""{"alert_name": 3}""")]
    [DataRow("""{"alert_name": "down", "target": "A"}""")]
    [DataRow("[]")]
    public void Another_JSON_value_does_not_select_an_alert(string requestBody)
    {
        Assert.AreEqual(
            """the request body must be {} or {"alert_name": "NAME"}, with the name of the alert as a string""",
            RefusalOf(requestBody));
    }

    [TestMethod]
    public void A_body_that_is_not_JSON_does_not_select_an_alert()
    {
        Assert.StartsWith("the request body is not valid JSON (", RefusalOf("{"));
    }

    private static string RefusalOf(string requestBody)
    {
        RequestRefusedException refusal = Assert.ThrowsExactly<RequestRefusedException>(
            () => ApiEndpoints.ReadAlertName(Encoding.UTF8.GetBytes(requestBody)));

        Assert.AreEqual(400, refusal.Status);
        return refusal.Message;
    }
}
