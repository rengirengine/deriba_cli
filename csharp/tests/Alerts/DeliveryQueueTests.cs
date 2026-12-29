using Deribad.Alerts;
using Deribad.Protocol;
using Deribad.Tests.Support;

namespace Deribad.Tests.Alerts;

[TestClass]
public sealed class DeliveryQueueTests
{
    private static readonly Recipient Desktop = TestData.DesktopRecipient;
    private static readonly Recipient Email = TestData.EmailRecipient("ops@example.org");
    private static readonly Recipient Program = TestData.ProgramRecipient("/hook");

    // A record compares lists by reference. The tests derive all notifications from this one, so that notifications
    // with the same values are equal.
    private static readonly Notification Raised = TestData.Notification();

    private readonly DeliveryQueue queue = new();

    [TestMethod]
    public void The_deliveries_start_in_their_order_and_at_most_8_of_them_run_at_the_same_time()
    {
        Add([.. Enumerable.Range(1, 10).Select(number => new AlertDelivery(RaisedOn($"Target{number}"), [Program]))]);
        List<Delivery> running = StartAll();

        Assert.AreSequenceEqual(
            Enumerable.Range(1, 8).Select(number => $"Target{number} Raised Program"), Describe(running));

        queue.Finish(running[4]);
        Assert.AreSequenceEqual(["Target9 Raised Program"], Describe(StartAll()));
        queue.Finish(running[0]);
        Assert.AreSequenceEqual(["Target10 Raised Program"], Describe(StartAll()));
    }

    [TestMethod]
    public void A_delivery_waits_for_the_running_one_for_the_same_alert_target_and_recipient()
    {
        Add(new AlertDelivery(RaisedOn("A"), [Program]));
        Delivery raisedOnA = StartAll().Single();

        Add(new AlertDelivery(ClearedOn("A"), [Program, Email]), new AlertDelivery(RaisedOn("B"), [Program]));
        Assert.AreSequenceEqual(["A Cleared Email", "B Raised Program"], Describe(StartAll()));

        queue.Finish(raisedOnA);
        Assert.AreSequenceEqual(["A Cleared Program"], Describe(StartAll()));
    }

    [TestMethod]
    public void A_new_delivery_replaces_a_waiting_one_for_the_same_alert_target_and_recipient()
    {
        Add(new AlertDelivery(RaisedOn("A"), [Program]));
        Delivery running = StartAll().Single();
        Add(new AlertDelivery(ClearedOn("A"), [Program]));
        Add(new AlertDelivery(RaisedOn("A"), [Program]));
        Assert.IsEmpty(StartAll());

        queue.Finish(running);
        Assert.AreSequenceEqual(["A Raised Program"], Describe(StartAll()));
        Assert.IsEmpty(queue.Waiting);
    }

    [TestMethod]
    public void The_desktop_comes_first_among_the_recipients_of_notifications_that_belong_together()
    {
        Add(new AlertDelivery(RaisedOn("A"), [Email]), new AlertDelivery(RaisedOn("B"), [Email, Desktop]));

        Assert.AreSequenceEqual(
            ["B Raised DesktopNotification", "A Raised Email", "B Raised Email"], Describe(StartAll()));
    }

    [TestMethod]
    public void One_desktop_notification_represents_all_that_wait_for_the_desktop()
    {
        Add(new AlertDelivery(RaisedOn("A"), [Desktop, Email]), new AlertDelivery(RaisedOn("B"), [Desktop]));
        List<Delivery> running = StartAll();
        Assert.AreSequenceEqual(["A Raised DesktopNotification", "A Raised Email"], Describe(running));
        Assert.AreSequenceEqual([RaisedOn("B")], running[0].Notification.GroupedWith);
        Assert.AreEqual(RaisedOn("A"), running[1].Notification);

        // The first notification is still being delivered, so these two are combined while they wait.
        Add(new AlertDelivery(ClearedOn("A"), [Desktop]));
        Add(new AlertDelivery(ClearedOn("B"), [Desktop]));
        Assert.IsEmpty(StartAll());

        queue.Finish(running[0]);
        Assert.AreEqual("Alert packetloss ended for 2 targets", StartAll().Single().Notification.Title);
    }

    [TestMethod]
    public void Test_deliveries_to_the_desktop_run_one_after_the_other_and_they_are_not_combined()
    {
        TaskCompletionSource<DeliveryResult> firstAnswer = new();
        TaskCompletionSource<DeliveryResult> secondAnswer = new();
        Notification test = Raised with { IsTest = true };
        queue.Add(new Delivery(test, Desktop, TestData.Mail) { Answer = firstAnswer });
        queue.Add(new Delivery(test, Desktop, TestData.Mail) { Answer = secondAnswer });
        Add(new AlertDelivery(RaisedOn("A"), [Desktop]));

        foreach (TaskCompletionSource<DeliveryResult>? answer in new[] { firstAnswer, secondAnswer, null })
        {
            Delivery delivery = StartAll().Single();
            Assert.AreSame(answer, delivery.Answer);
            queue.Finish(delivery);
        }
    }

    private static Notification RaisedOn(string targetIdentifier)
    {
        return Raised with { TargetIdentifier = targetIdentifier };
    }

    private static Notification ClearedOn(string targetIdentifier)
    {
        return RaisedOn(targetIdentifier) with { Transition = AlertTransition.Cleared };
    }

    private static IEnumerable<string> Describe(IEnumerable<Delivery> deliveries)
    {
        return deliveries.Select(delivery =>
            $"{delivery.Notification.TargetIdentifier} {delivery.Notification.Transition} " +
            $"{delivery.Recipient.RecipientKind}");
    }

    private void Add(params AlertDelivery[] alertDeliveries)
    {
        queue.AddAll(alertDeliveries, TestData.Mail);
    }

    /// <summary>Starts all deliveries that can start, and returns them.</summary>
    private List<Delivery> StartAll()
    {
        List<Delivery> started = [];

        while (queue.StartNext() is { } delivery)
        {
            started.Add(delivery);
        }

        return started;
    }
}
