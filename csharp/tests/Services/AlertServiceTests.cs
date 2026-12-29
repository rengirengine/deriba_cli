using System.Text.Json.Nodes;
using System.Threading.Channels;
using Deribad.Alerts;
using Deribad.Api;
using Deribad.Events;
using Deribad.Protocol;
using Deribad.Services;
using Deribad.Tests.Support;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Services;

/// <summary>
/// Runs <see cref="AlertService"/> with functions that replace the worker and the programs that deliver notifications.
/// TrackedAlertsTests.cs tests the rules of the alerts.
/// </summary>
[TestClass]
public sealed class AlertServiceTests : DirectoryTest, IDisposable
{
    private static readonly Recipient OnCall = EmailRecipient("oncall@example.org");

    // In this configuration, the alert "down" notifies the desktop, and the target A has an additional recipient.
    private static readonly LoadedConfiguration AlertingConfiguration = Configuration(
        [
            Target("A") with { AlertNames = ["down"], AdditionalRecipients = [OnCall] },
            Target("B") with { AlertNames = ["down"] },
        ],
        Alert("down"));

    private readonly long now = Clock.StartOfMinute(Clock.NowUnixSeconds);

    private readonly EventCollector events = new();

    private readonly List<IReadOnlyList<RequestedEvaluation>> evaluated = [];

    // The deliveries to the desktop and to the email address run in parallel.
    private readonly Channel<Delivery> desktopDeliveries = Channel.CreateUnbounded<Delivery>();

    private readonly Channel<Delivery> emailDeliveries = Channel.CreateUnbounded<Delivery>();

    private readonly List<Service> startedServices = [];

    private readonly DeliveryService deliveries;

    // Tests replace these functions.
    private Func<IReadOnlyList<RequestedEvaluation>, IReadOnlyList<PatternOutcome>> evaluate = MatchPacketLoss;

    private Func<string?> findPlaceOfProblem = () => null;

    private Func<Recipient, Task<string?>> deliver = _ => Task.FromResult<string?>(null);

    public AlertServiceTests()
    {
        deliveries = new DeliveryService(DeliverAsync, events.RecordAsync, new TestLog());
    }

    private string StatePath => PathOf("alerts.json");

    [TestInitialize]
    public async Task StartDeliveries()
    {
        await deliveries.StartAsync(CancellationToken.None);
        startedServices.Add(deliveries);
    }

    [TestCleanup]
    public async Task StopServices()
    {
        foreach (Service service in startedServices)
        {
            await service.StopAsync();
        }
    }

    public void Dispose()
    {
        deliveries.Dispose();
    }

    [TestMethod]
    public async Task The_notifications_of_one_minute_are_delivered_together_and_each_alert_has_its_own_event()
    {
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100), TargetMinute("B", 100))]);

        Delivery desktop = await NextAsync(desktopDeliveries);
        Assert.AreSequenceEqual(["A Raised", "B Raised"], DescribeAlerts(desktop));
        Assert.AreEqual(DesktopRecipient, desktop.Recipient);
        Assert.AreEqual(Mail, desktop.MailSettings);

        Delivery email = await NextAsync(emailDeliveries);
        Assert.AreSequenceEqual(["A Raised"], DescribeAlerts(email));
        Assert.AreEqual(OnCall, email.Recipient);
        Assert.AreEqual(Mail, email.MailSettings);

        RecorderEvent raisedOnA = await NextEventAsync("alert_raised");
        Assert.AreEqual(DescribeStart("A", "a.example"), raisedOnA.Description);
        Assert.AreEqual(2, raisedOnA.Details!["recipient_count"]!.GetValue<int>());
        Assert.AreEqual(now, raisedOnA.OccurredAtUnixSeconds);

        RecorderEvent raisedOnB = await NextEventAsync("alert_raised");
        Assert.AreEqual(DescribeStart("B", "b.example"), raisedOnB.Description);
        await AssertDownIsActiveAsync(alerts, ("A", now), ("B", now));

        await alerts.HandleMinutesAsync([MinuteUntil(now + 60, TargetMinute("A", 0), TargetMinute("B", 100))]);
        Assert.AreSequenceEqual(["A Cleared"], DescribeAlerts(await NextAsync(desktopDeliveries)));
        Assert.AreSequenceEqual(["A Cleared"], DescribeAlerts(await NextAsync(emailDeliveries)));
        await AssertDownIsActiveAsync(alerts, ("B", now));

        string DescribeStart(string targetIdentifier, string host)
        {
            string minuteStart = Clock.LocalTimeOfDay(now - 60, now - 60);
            string minuteEnd = Clock.LocalTimeOfDay(now, now);

            return $"The alert down started for {targetIdentifier}. 100% of the pings to {host} were lost " +
                $"between {minuteStart} and {minuteEnd}, compared with the threshold of 0%.";
        }
    }

    [TestMethod]
    public async Task A_notification_about_the_start_of_a_problem_names_its_place()
    {
        int requests = 0;

        findPlaceOfProblem = () =>
        {
            requests++;
            return "The problem is in your Wi-Fi connection.";
        };

        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100), TargetMinute("B", 100))]);

        Assert.AreSequenceEqual(
            ["The problem is in your Wi-Fi connection.", "The problem is in your Wi-Fi connection."],
            AlertsIn(await NextAsync(desktopDeliveries)).Select(notification => notification.Place));

        Assert.AreEqual(1, requests);

        // Notifications about the end of a problem do not name a cause.
        await alerts.HandleMinutesAsync([MinuteUntil(now + 60, TargetMinute("A", 0), TargetMinute("B", 0))]);
        Delivery cleared = await NextAsync(desktopDeliveries);
        Assert.AreSequenceEqual(["A Cleared", "B Cleared"], DescribeAlerts(cleared));
        Assert.AreSequenceEqual([null, null], AlertsIn(cleared).Select(notification => notification.Place));
        Assert.AreEqual(1, requests);
    }

    [TestMethod]
    public async Task A_notification_is_sent_without_the_place_if_the_worker_does_not_respond()
    {
        findPlaceOfProblem = () => throw new WorkerException(WorkerException.DidNotAnswer, "late");
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);

        Delivery raised = await NextAsync(desktopDeliveries);
        Assert.AreSequenceEqual(["A Raised"], DescribeAlerts(raised));
        Assert.IsNull(raised.Notification.Place);
    }

    [TestMethod]
    public async Task The_start_of_an_alert_is_recorded_before_the_worker_is_asked_for_the_place()
    {
        bool isRecorded = false;

        findPlaceOfProblem = () =>
        {
            isRecorded = events.HasNext;
            return null;
        };

        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        Assert.IsTrue(isRecorded);
    }

    [TestMethod]
    public async Task The_notifications_about_removed_alerts_use_the_previous_mail_settings()
    {
        var newMail = new MailSettings { Sender = "new@test", SendmailProgram = "" };
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        Assert.AreEqual(Mail, (await NextAsync(emailDeliveries)).MailSettings);

        await alerts.ConfigureAsync(Configuration([Target("A"), Target("B")]) with { Mail = newMail });
        Delivery cleared = await NextAsync(emailDeliveries);
        Assert.AreSequenceEqual(["A Cleared"], DescribeAlerts(cleared));
        Assert.AreEqual(Mail, cleared.MailSettings);

        await alerts.ConfigureAsync(AlertingConfiguration with { Mail = newMail });
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        Assert.AreEqual(newMail, (await NextAsync(emailDeliveries)).MailSettings);
    }

    [TestMethod]
    public async Task A_reload_that_removes_several_alerts_delivers_their_notifications_together()
    {
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100), TargetMinute("B", 100))]);
        await NextAsync(desktopDeliveries);
        await NextEventAsync("alert_raised");
        await NextEventAsync("alert_raised");

        await alerts.ConfigureAsync(Configuration([Target("A"), Target("B")]));
        Assert.AreSequenceEqual(["A Cleared", "B Cleared"], DescribeAlerts(await NextAsync(desktopDeliveries)));

        RecorderEvent cleared = await NextEventAsync("alert_cleared");
        Assert.AreEqual("A", cleared.Details!["target_identifier"]!.GetValue<string>());
        Assert.AreEqual("removed_from_configuration", cleared.Details["reason"]!.GetValue<string>());
        await AssertDownIsActiveAsync(alerts);
    }

    // Such a delay occurs if the computer was asleep between the minute and the arrival of its record.
    [TestMethod]
    public async Task The_alerts_are_not_evaluated_for_a_minute_that_ended_more_than_5_minutes_ago()
    {
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now - (6 * 60), TargetMinute("A", 100))]);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        RequestedEvaluation evaluation = Assert.ContainsSingle(Assert.ContainsSingle(evaluated));
        Assert.HasCount(2, evaluation.Minutes);
    }

    [TestMethod]
    public async Task The_minutes_of_a_response_are_evaluated_in_turn_and_saved_together()
    {
        List<IReadOnlyList<double>> savedLosses = [];

        evaluate = _ =>
        {
            savedLosses.Add(ReadSavedLosses());
            return [PatternOutcome.DoesNotMatch];
        };

        AlertService alerts = await StartAsync(AlertingConfiguration);

        await alerts.HandleMinutesAsync(
            [MinuteUntil(now - 60, TargetMinute("A", 10)), MinuteUntil(now, TargetMinute("A", 20))]);

        Assert.HasCount(2, evaluated);
        Assert.AreSequenceEqual([10.0], LossesOf(evaluated[0]));
        Assert.AreSequenceEqual([10.0, 20.0], LossesOf(evaluated[1]));
        Assert.HasCount(2, savedLosses);
        Assert.IsEmpty(savedLosses[0]);
        Assert.IsEmpty(savedLosses[1]);
        Assert.AreSequenceEqual([10.0, 20.0], ReadSavedLosses());
    }

    [TestMethod]
    public async Task An_evaluation_that_the_worker_cannot_perform_has_an_event()
    {
        evaluate = _ => throw new WorkerException(WorkerException.Unavailable, "the worker restarts");
        await AssertNotEvaluatedAsync("the worker restarts");
    }

    [TestMethod]
    [DataRow(0, "the process that sends the pings returned 0 evaluations instead of 1")]
    [DataRow(2, "the process that sends the pings returned 2 evaluations instead of 1")]
    public async Task A_wrong_number_of_evaluations_has_an_event(int returnedEvaluations, string expectedProblem)
    {
        evaluate = _ => [.. Enumerable.Repeat(PatternOutcome.Matches, returnedEvaluations)];
        await AssertNotEvaluatedAsync(expectedProblem);
    }

    [TestMethod]
    public async Task A_worker_that_receives_the_signal_to_stop_does_not_lead_to_an_event()
    {
        evaluate = _ => throw new WorkerException(WorkerException.Stopping, "the worker received a signal to stop");
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 50))]);
        Assert.HasCount(1, evaluated);
        await AssertDownIsActiveAsync(alerts);
        events.AssertEmpty();
    }

    [TestMethod]
    public async Task Each_recipient_receives_one_test_notification_and_failures_have_their_message()
    {
        const int EmailMilliseconds = 40;

        deliver = async recipient =>
        {
            if (recipient.RecipientKind == RecipientKind.DesktopNotification)
            {
                return null;
            }

            await Task.Delay(EmailMilliseconds);
            return "the program /usr/sbin/sendmail ended with the exit status 1";
        };

        AlertService alerts = await StartAsync(Configuration(
            [Target("A") with { AlertNames = ["down"], AdditionalRecipients = [OnCall] }], Alert("down")));

        IReadOnlyList<TestDelivery> results = await alerts.TestAsync(null);
        Assert.HasCount(2, results);

        var expectedForDesktop = new TestDelivery
        {
            AlertName = "down",
            TargetIdentifier = "A",
            Recipient = "notification",
            RecipientKind = RecipientKind.DesktopNotification,
            Succeeded = true,
            ErrorMessage = null,
            DurationMilliseconds = results[0].DurationMilliseconds,
        };

        Assert.AreEqual(expectedForDesktop, results[0]);
        Assert.AreEqual("oncall@example.org", results[1].Recipient);
        Assert.AreEqual(RecipientKind.Email, results[1].RecipientKind);
        Assert.IsFalse(results[1].Succeeded);
        Assert.AreEqual("the program /usr/sbin/sendmail ended with the exit status 1", results[1].ErrorMessage);
        Assert.IsGreaterThanOrEqualTo(EmailMilliseconds, results[1].DurationMilliseconds);

        Delivery delivered = await NextAsync(desktopDeliveries);
        Assert.IsTrue(delivered.Notification.IsTest);
        Assert.AreEqual("A", delivered.Notification.TargetIdentifier);
        Assert.AreEqual(DesktopRecipient, delivered.Recipient);
        Assert.AreEqual(Mail, delivered.MailSettings);

        // The deliveries run in parallel, so their events can have any order.
        RecorderEvent[] tests = [await NextEventAsync("alert_tested"), await NextEventAsync("alert_tested")];
        RecorderEvent succeeded = tests.Single(test => test.Details!["succeeded"]!.GetValue<bool>());
        RecorderEvent failed = tests.Single(test => test != succeeded);

        Assert.AreEqual(
            "The recorder sent the test message of the alert down for A to the desktop.", succeeded.Description);

        AssertJson(
            """
            {
              "alert_name": "down",
              "target_identifier": "A",
              "recipient": "notification",
              "recipient_kind": "desktop_notification",
              "succeeded": true,
              "error_message": null
            }
            """,
            succeeded.Details!);

        Assert.AreEqual(
            "The recorder could not send the test message of the alert down for A to oncall@example.org: " +
            "the program /usr/sbin/sendmail ended with the exit status 1.",
            failed.Description);

        Assert.AreEqual("oncall@example.org", failed.Details!["recipient"]!.GetValue<string>());

        Assert.HasCount(2, await alerts.TestAsync("down"));
        Assert.IsTrue((await NextAsync(desktopDeliveries)).Notification.IsTest);
        await AssertNoFurtherDeliveryAsync();
    }

    [TestMethod]
    public async Task A_recipient_in_both_lists_receives_one_test_notification()
    {
        AlertService alerts = await StartAsync(Configuration(
            [
                Target("A") with { AlertNames = ["down"], AdditionalRecipients = [DesktopRecipient] },
                Target("B") with { AlertNames = ["down"], AdditionalRecipients = [OnCall] },
            ],
            Alert("down")));

        Assert.AreSequenceEqual(
            [("notification", "A"), ("oncall@example.org", "B")],
            (await alerts.TestAsync(null)).Select(delivery => (delivery.Recipient, delivery.TargetIdentifier)));
    }

    [TestMethod]
    public async Task The_test_notifications_of_all_alerts_have_the_order_of_the_configuration()
    {
        AlertService alerts = await StartAsync(Configuration(
            [
                Target("B") with { AlertNames = ["loss"], AdditionalRecipients = [OnCall] },
                Target("A") with { AlertNames = ["loss", "down"] },
            ],
            Alert("down"),
            Alert("loss")));

        Assert.AreSequenceEqual(
            [("down", "A", "notification"), ("loss", "B", "notification"), ("loss", "B", "oncall@example.org")],
            (await alerts.TestAsync(null))
                .Select(delivery => (delivery.AlertName, delivery.TargetIdentifier, delivery.Recipient)));
    }

    [TestMethod]
    public async Task A_test_of_an_unknown_or_unused_alert_is_refused_with_an_explanation()
    {
        AlertService alerts = await StartAsync(AlertingConfiguration);

        RequestRefusedException unknown =
            await Assert.ThrowsExactlyAsync<RequestRefusedException>(() => alerts.TestAsync("dwn"));

        Assert.AreEqual(404, unknown.Status);
        Assert.AreEqual("unknown alert \"dwn\". The only available alert is \"down\"", unknown.Message);

        await alerts.ConfigureAsync(Configuration([Target("A")], Alert("down")));

        RequestRefusedException unused =
            await Assert.ThrowsExactlyAsync<RequestRefusedException>(() => alerts.TestAsync("down"));

        Assert.AreEqual(422, unused.Status);

        Assert.AreEqual(
            "none of the targets uses the alert \"down\". " +
            "Add the name of the alert to the setting \"alerts\" of a target",
            unused.Message);

        Assert.IsEmpty(await alerts.TestAsync(null));
    }

    [TestMethod]
    public async Task The_histories_and_the_active_alerts_continue_after_a_restart()
    {
        AlertService previous = await StartAsync(AlertingConfiguration);
        await previous.HandleMinutesAsync([MinuteUntil(now - 180, TargetMinute("A", 100))]);
        await previous.HandleMinutesAsync([MinuteUntil(now - 120, TargetMinute("A", 100))]);
        Assert.AreSequenceEqual(["A Raised"], DescribeAlerts(await NextAsync(desktopDeliveries)));
        await NextEventAsync("alert_raised");
        await AssertDownIsActiveAsync(previous, ("A", now - 180));
        await previous.StopAsync();

        AlertService alerts = await StartAsync(AlertingConfiguration);
        await AssertDownIsActiveAsync(alerts, ("A", now - 180));
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        RequestedEvaluation evaluation = Assert.ContainsSingle(evaluated[^1]);
        Assert.IsTrue(evaluation.CompleteSinceStart);

        // One minute is missing in the history. The worker detects such gaps.
        Assert.AreSequenceEqual(
            [now - 180, now - 120, now], evaluation.Minutes.Select(minute => minute.StartUnixSeconds + 60));

        await AssertNoFurtherDeliveryAsync();
        await alerts.HandleMinutesAsync([MinuteUntil(now + 60, TargetMinute("A", 0))]);
        Assert.AreSequenceEqual(["A Cleared"], DescribeAlerts(await NextAsync(desktopDeliveries)));
        await NextEventAsync("alert_cleared");
        events.AssertEmpty();
    }

    // The previous daemon may still be evaluating its last minute when the next one starts. It has saved the result
    // when the worker of the next daemon has loaded the configuration.
    [TestMethod]
    public async Task The_saved_state_is_read_together_with_the_first_configuration()
    {
        AlertService previous = await StartAsync(AlertingConfiguration);
        await previous.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        await NextEventAsync("alert_raised");
        await previous.StopAsync();
        string savedState = File.ReadAllText(StatePath);

        File.WriteAllText(StatePath, "{not json");
        AlertService alerts = await StartWithoutConfigurationAsync(TestDirectory);
        File.WriteAllText(StatePath, savedState);
        await alerts.ConfigureAsync(AlertingConfiguration);
        await AssertDownIsActiveAsync(alerts, ("A", now));
        events.AssertEmpty();
    }

    [TestMethod]
    public async Task The_saved_state_contains_the_way_in_which_each_target_is_measured()
    {
        Target target = Target("A") with
        {
            ProbeType = "TCPPing",
            IpVersion = 4,
            Settings = new Dictionary<string, string> { ["port"] = "443" },
            AlertNames = ["down"],
        };

        AlertService alerts = await StartAsync(Configuration([target], Alert("down")));
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 100))]);
        await AssertDownIsActiveAsync(alerts, ("A", now));

        AssertJson(
            $$"""
            {
              "format_version": 3,
              "active_alerts": [
                {"target_identifier": "A", "alert_name": "down", "raised_at_unix_seconds": {{now}}}
              ],
              "histories": [
                {
                  "target_identifier": "A",
                  "host": "a.example",
                  "probe_type": "TCPPing",
                  "ip_version": 4,
                  "settings": {"port": "443"},
                  "capacity": 3,
                  "complete_since_start": true,
                  "address": "192.0.2.1",
                  "minutes": [
                    {
                      "start_unix_seconds": {{now - 60}},
                      "measured_seconds": 60,
                      "sent": 60,
                      "lost": 60,
                      "not_sent": 0,
                      "loss_percent": 100,
                      "median_milliseconds": null
                    }
                  ]
                }
              ]
            }
            """,
            ReadSavedState());
    }

    [TestMethod]
    public async Task A_target_that_was_changed_while_the_recorder_was_stopped_starts_over()
    {
        AlertService previous = await StartAsync(AlertingConfiguration);
        await previous.HandleMinutesAsync([MinuteUntil(now - 60, TargetMinute("A", 100))]);
        await AssertDownIsActiveAsync(previous, ("A", now - 60));
        await NextAsync(desktopDeliveries);
        await NextEventAsync("alert_raised");
        await previous.StopAsync();

        Target corrected = Target("A") with { Host = "corrected.example", AlertNames = ["down"] };
        AlertService alerts = await StartAsync(Configuration([corrected], Alert("down")));
        RecorderEvent cleared = await NextEventAsync("alert_cleared");
        Assert.AreEqual("target_changed", cleared.Details!["reason"]!.GetValue<string>());
        Assert.IsEmpty(cleared.Details["recipients"]!.AsArray());
        await AssertDownIsActiveAsync(alerts);
        await AssertNoFurtherDeliveryAsync();

        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 0))]);
        RequestedEvaluation evaluation = Assert.ContainsSingle(evaluated[^1]);
        Assert.HasCount(1, evaluation.Minutes);
        Assert.IsTrue(evaluation.CompleteSinceStart);
    }

    // For a malformed entry, the description names the missing fields.
    [TestMethod]
    [DataRow("""{"format_version": 2, "active_alerts": [], "histories": []}""", "the format version is 2 instead of 3")]
    [DataRow("""{"format_version": 3, "active_alerts": []}""", "a field is missing or has the wrong type (at $)")]
    [DataRow("""{"format_version": 3, "active_alerts": [{}], "histories": []}""", "(at $.active_alerts[0])")]
    [DataRow("""{"format_version": 3, "active_alerts": [], "histories": [{}]}""", "(at $.histories[0])")]
    [DataRow("[]", "alerts.json: the file does not contain a JSON object.")]
    [DataRow("{not json", "alerts.json: ")]
    public async Task A_saved_state_of_another_format_is_reported_and_not_restored(string text, string expectedMessage)
    {
        File.WriteAllText(StatePath, text);
        AlertService alerts = await StartAsync(AlertingConfiguration);
        RecorderEvent notRestored = await NextEventAsync("alert_state_not_restored");

        Assert.StartsWith(
            "The recorder could not restore the active alerts and the results of the latest minutes from before its " +
            "restart, because it cannot use the file ",
            notRestored.Description);

        Assert.EndsWith(
            ". Deriba may notify you again about alerts that are still active.", notRestored.Description);

        Assert.Contains(expectedMessage, notRestored.Description);
        await AssertDownIsActiveAsync(alerts);
        Assert.AreEqual(3, ReadSavedState()["format_version"]!.GetValue<int>());
    }

    [TestMethod]
    public async Task A_state_that_cannot_be_written_is_reported_once_and_the_alerts_work()
    {
        // The state directory is a file, so all writes fail.
        string notADirectory = PathOf("state");
        File.WriteAllText(notADirectory, "");
        AlertService alerts = await StartAsync(AlertingConfiguration, notADirectory);
        RecorderEvent notSaved = await NextEventAsync("alert_state_not_saved");

        Assert.StartsWith(
            "The recorder could not save the active alerts and the results of the latest minutes, because it " +
            "cannot write the file ",
            notSaved.Description);

        Assert.EndsWith(
            ". If the recorder restarts before it can save them, Deriba may notify you again about alerts that are " +
            "still active.",
            notSaved.Description);

        await alerts.HandleMinutesAsync([MinuteUntil(now - 60, TargetMinute("A", 100))]);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 0))]);
        Assert.AreSequenceEqual(["A Raised"], DescribeAlerts(await NextAsync(desktopDeliveries)));
        Assert.AreSequenceEqual(["A Cleared"], DescribeAlerts(await NextAsync(desktopDeliveries)));
        await NextEventAsync("alert_raised");
        await NextEventAsync("alert_cleared");
        events.AssertEmpty();
    }

    private async Task<AlertService> StartAsync(LoadedConfiguration configuration, string? stateDirectory = null)
    {
        AlertService alerts = await StartWithoutConfigurationAsync(stateDirectory ?? TestDirectory);
        await alerts.ConfigureAsync(configuration);
        return alerts;
    }

    private async Task<AlertService> StartWithoutConfigurationAsync(string stateDirectory)
    {
        var alerts = new AlertService(
            stateDirectory,
            evaluations =>
            {
                evaluated.Add(evaluations);
                return Task.FromResult(evaluate(evaluations));
            },
            () => Task.FromResult(findPlaceOfProblem()),
            deliveries,
            events.RecordAsync);

        await alerts.StartAsync(CancellationToken.None);
        startedServices.Add(alerts);
        return alerts;
    }

    // An alert matches if the latest minute has packet loss.
    private static IReadOnlyList<PatternOutcome> MatchPacketLoss(IReadOnlyList<RequestedEvaluation> evaluations)
    {
        return
        [
            .. evaluations.Select(evaluation =>
                evaluation.Minutes[^1].LossPercent == 0 ? PatternOutcome.DoesNotMatch : PatternOutcome.Matches),
        ];
    }

    private Task<string?> DeliverAsync(Notification notification, Recipient recipient, MailSettings mailSettings)
    {
        Channel<Delivery> channel =
            recipient.RecipientKind == RecipientKind.DesktopNotification ? desktopDeliveries : emailDeliveries;

        channel.Writer.TryWrite(new Delivery(notification, recipient, mailSettings));
        return deliver(recipient);
    }

    private static async Task<Delivery> NextAsync(Channel<Delivery> channel)
    {
        return await channel.Reader.ReadAsync().AsTask().WaitAsync(Waiting.Limit);
    }

    private async Task<RecorderEvent> NextEventAsync(string expectedKind)
    {
        RecorderEvent next = await events.NextAsync();
        Assert.AreEqual(expectedKind, next.Kind, next.Description);
        return next;
    }

    /// <summary>
    /// Fails if there is a delivery that the test has not read. Every alert in these tests notifies the desktop, which
    /// receives one notification at a time in the order of the requests.
    /// </summary>
    private async Task AssertNoFurtherDeliveryAsync()
    {
        var last = new TestNotification(Notification(), DesktopRecipient);
        await deliveries.DeliverTestAsync(last, Mail);
        Assert.AreSame(last.Notification, (await NextAsync(desktopDeliveries)).Notification);
    }

    private async Task AssertNotEvaluatedAsync(string expectedProblem)
    {
        AlertService alerts = await StartAsync(AlertingConfiguration);
        await alerts.HandleMinutesAsync([MinuteUntil(now, TargetMinute("A", 50))]);
        RecorderEvent notEvaluated = await NextEventAsync("alerts_not_evaluated");

        Assert.AreEqual(
            $"The recorder could not compare the latest minute with the patterns of the alerts: {expectedProblem}.",
            notEvaluated.Description);

        Assert.AreEqual(now, notEvaluated.OccurredAtUnixSeconds);
        Assert.IsNull(notEvaluated.Details);
        await AssertDownIsActiveAsync(alerts);
        await AssertNoFurtherDeliveryAsync();
    }

    /// <summary>Checks on which targets the alert "down" is active and when it was raised.</summary>
    private static async Task AssertDownIsActiveAsync(
        AlertService alerts, params (string TargetIdentifier, long RaisedAtUnixSeconds)[] expected)
    {
        IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>> expectedAlerts = expected.ToDictionary(
            target => target.TargetIdentifier,
            IReadOnlyList<ActiveAlert> (target) => [new ActiveAlert("down", target.RaisedAtUnixSeconds)]);

        Assert.AreEquivalent(expectedAlerts, await alerts.ActiveAlertsAsync());
    }

    private static void AssertJson(string expected, JsonNode actual)
    {
        Assert.IsTrue(JsonNode.DeepEquals(JsonNode.Parse(expected), actual), actual.ToJsonString());
    }

    // A desktop notification combines all alerts of a minute.
    private static IReadOnlyList<Notification> AlertsIn(Delivery delivery)
    {
        return [delivery.Notification, .. delivery.Notification.GroupedWith];
    }

    private static IEnumerable<string> DescribeAlerts(Delivery delivery)
    {
        return AlertsIn(delivery).Select(alert => $"{alert.TargetIdentifier} {alert.Transition}");
    }

    private static MinuteRecord MinuteUntil(long endUnixSeconds, params IReadOnlyList<TargetMinute> targets)
    {
        return MinuteAt(endUnixSeconds - Clock.MinuteSeconds, targets);
    }

    private static IEnumerable<double> LossesOf(IReadOnlyList<RequestedEvaluation> evaluations)
    {
        return Assert.ContainsSingle(evaluations).Minutes.Select(minute => minute.LossPercent!.Value);
    }

    private JsonNode ReadSavedState()
    {
        return JsonNode.Parse(File.ReadAllText(StatePath))!;
    }

    // Returns the packet loss in the saved minutes of the target A.
    private double[] ReadSavedLosses()
    {
        JsonArray minutes = ReadSavedState()["histories"]![0]!["minutes"]!.AsArray();
        return [.. minutes.Select(minute => minute!["loss_percent"]!.GetValue<double>())];
    }
}
