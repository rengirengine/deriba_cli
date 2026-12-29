using Deribad.Alerts;
using Deribad.Events;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class DeliveryServiceTests : DirectoryTest
{
    private readonly EventCollector events = new();
    private readonly TestLog log = new();
    private readonly List<DeliveryService> startedServices = [];

    [TestCleanup]
    public async Task StopServices()
    {
        foreach (DeliveryService service in startedServices)
        {
            await service.StopAsync();
        }
    }

    [TestMethod]
    public async Task An_alert_program_receives_the_end_of_an_alert_only_after_it_has_finished_with_the_start()
    {
        DeliveryService service = await StartAsync(new Notifier(TestDirectory, notifierProgram: null).DeliverAsync);
        Recipient program = WriteHangingProgram();

        service.Deliver(Notify(program, AlertTransition.Raised, "A", "B", "C"), TestData.Mail);
        await Waiting.UntilAsync(() => ReadRuns("started").Length == 3);

        // The service receives these notifications before the first program ends.
        service.Deliver(Notify(program, AlertTransition.Cleared, "A", "B"), TestData.Mail);
        ReleasePrograms();
        await Waiting.UntilAsync(() => ReadRuns("ended").Length == 5);

        ILookup<char, string> runsByTarget = ReadRuns().ToLookup(line => line[0]);
        Assert.AreSequenceEqual(["A 1 started", "A 1 ended", "A 0 started", "A 0 ended"], runsByTarget['A']);
        Assert.AreSequenceEqual(["B 1 started", "B 1 ended", "B 0 started", "B 0 ended"], runsByTarget['B']);
        Assert.AreSequenceEqual(["C 1 started", "C 1 ended"], runsByTarget['C']);
    }

    [TestMethod]
    public async Task Several_calls_with_programs_that_hang_never_run_more_than_8_programs_together()
    {
        DeliveryService service = await StartAsync(new Notifier(TestDirectory, notifierProgram: null).DeliverAsync);
        Recipient program = WriteHangingProgram();

        foreach (int call in Enumerable.Range(1, 3))
        {
            string[] targets = [.. Enumerable.Range(1, 6).Select(number => $"Target{call}{number}")];
            service.Deliver(Notify(program, AlertTransition.Raised, targets), TestData.Mail);
        }

        await Waiting.UntilAsync(() => ReadRuns("started").Length == 8);
        ReleasePrograms();
        await Waiting.UntilAsync(() => ReadRuns("ended").Length == 18);

        int running = 0;
        int mostRunning = 0;

        foreach (string line in ReadRuns())
        {
            running += line.EndsWith("started", StringComparison.Ordinal) ? 1 : -1;
            mostRunning = Math.Max(mostRunning, running);
        }

        Assert.AreEqual(8, mostRunning);
    }

    [TestMethod]
    public async Task A_stop_records_the_notifications_that_still_wait()
    {
        DeliveryService service = await StartAsync((_, _, _) => new TaskCompletionSource<string?>().Task);
        Recipient program = TestData.ProgramRecipient("/hook");
        string[] targets = [.. Enumerable.Range(1, 10).Select(number => $"Target{number}")];
        service.Deliver(Notify(program, AlertTransition.Raised, targets), TestData.Mail);

        // No event is recorded for a test delivery, because its caller receives the error.
        Task<DeliveryResult> testDelivery = service.DeliverTestAsync(Test("Target11", program), TestData.Mail);
        await service.StopAsync();
        ServiceEndedException error = await Assert.ThrowsExactlyAsync<ServiceEndedException>(() => testDelivery);
        Assert.IsNull(error.InnerException);

        foreach (string target in new[] { "Target9", "Target10" })
        {
            RecorderEvent failed = await NextFailureAsync(target);

            Assert.AreEqual(
                $"The recorder could not send the notification \"Alert packetloss started for {target}\" to the " +
                "program /hook: the recorder stopped before it could start the delivery.",
                failed.Description);
        }

        events.AssertEmpty();
    }

    [TestMethod]
    public async Task A_failed_delivery_is_recorded_with_the_number_of_its_notifications()
    {
        DeliveryService service = await StartAsync((_, _, _) => Task.FromResult<string?>("it is broken"));
        service.Deliver(Notify(TestData.DesktopRecipient, AlertTransition.Raised, "A", "B"), TestData.Mail);
        RecorderEvent failed = await NextFailureAsync("A");

        Assert.AreEqual(
            "The recorder could not send the notification \"Alert packetloss started for 2 targets\" to the desktop: " +
            "it is broken.",
            failed.Description);

        Assert.AreEqual(
            """
            {"alert_name":"packetloss","target_identifier":"A","recipient":"notification","notification_count":2}
            """,
            failed.Details!.ToJsonString());
    }

    [TestMethod]
    public async Task An_internal_error_of_a_delivery_is_recorded_and_the_service_continues()
    {
        DeliveryService service = await StartAsync((notification, _, _) => notification.TargetIdentifier == "A"
            ? throw new InvalidOperationException("a bug")
            : Task.FromResult<string?>("it is broken"));

        service.Deliver(Notify(TestData.DesktopRecipient, AlertTransition.Raised, "A"), TestData.Mail);

        Assert.AreEqual(
            "The recorder could not send the notification \"Alert packetloss started for A\" to the desktop: " +
            "an internal error prevented the delivery. The details are in the recorder log.",
            (await NextFailureAsync("A")).Description);

        Assert.AreSequenceEqual(
            ["[error] The recorder could not deliver a notification because of an internal error."], log.Entries);

        service.Deliver(Notify(TestData.DesktopRecipient, AlertTransition.Raised, "B"), TestData.Mail);
        await NextFailureAsync("B");
    }

    [TestMethod]
    public async Task A_test_delivery_returns_its_result_and_its_duration_and_a_failure_is_not_an_event()
    {
        DeliveryService service = await StartAsync(async (notification, _, _) =>
        {
            await Task.Delay(20);
            return notification.TargetIdentifier == "A" ? null : "it is broken";
        });

        DeliveryResult success =
            await service.DeliverTestAsync(Test("A", TestData.DesktopRecipient), TestData.Mail);

        Assert.IsNull(success.ErrorMessage);
        Assert.IsGreaterThanOrEqualTo(20, success.DurationMilliseconds);

        DeliveryResult failure =
            await service.DeliverTestAsync(Test("B", TestData.DesktopRecipient), TestData.Mail);

        Assert.AreEqual("it is broken", failure.ErrorMessage);
        events.AssertEmpty();
    }

    private static AlertDelivery[] Notify(Recipient recipient, AlertTransition transition, params string[] targets)
    {
        return
        [
            .. targets.Select(target => new AlertDelivery(
                TestData.Notification() with { TargetIdentifier = target, Transition = transition }, [recipient])),
        ];
    }

    private static TestNotification Test(string target, Recipient recipient)
    {
        return new TestNotification(
            TestData.Notification() with { TargetIdentifier = target, IsTest = true }, recipient);
    }

    private async Task<DeliveryService> StartAsync(
        Func<Notification, Recipient, MailSettings, Task<string?>> deliver)
    {
        var service = new DeliveryService(deliver, events.RecordAsync, log);
        startedServices.Add(service);
        await service.StartAsync(CancellationToken.None);
        return service;
    }

    private async Task<RecorderEvent> NextFailureAsync(string target)
    {
        RecorderEvent failed = await events.NextAsync();
        Assert.AreEqual("notification_failed", failed.Kind);
        Assert.AreEqual(target, failed.Details!["target_identifier"]!.GetValue<string>());
        return failed;
    }

    /// <summary>
    /// Writes an alert program that waits until the test creates the file <c>released</c>. The program logs its target
    /// and its last argument at the start and at the end. The last argument is 1 for a raised alert and 0 for a cleared
    /// one.
    /// </summary>
    private Recipient WriteHangingProgram()
    {
        // The program also ends if the test has failed and its directory was deleted.
        string program = WriteProgram("hook", $"""
            #!/bin/sh
            cd "{TestDirectory}"
            echo "$2 $6 started" >> runs
            while [ -e runs ] && [ ! -e released ]; do sleep 0.05; done
            echo "$2 $6 ended" >> runs
            """);

        return TestData.ProgramRecipient(program);
    }

    private void ReleasePrograms()
    {
        File.WriteAllText(PathOf("released"), "");
    }

    /// <summary>Returns the lines with the given ending that the programs have logged.</summary>
    private string[] ReadRuns(string ending = "")
    {
        return File.Exists(PathOf("runs"))
            ? [.. File.ReadLines(PathOf("runs")).Where(line => line.EndsWith(ending, StringComparison.Ordinal))]
            : [];
    }
}
