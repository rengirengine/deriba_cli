using System.Text.RegularExpressions;
using Deribad.Alerts;
using Deribad.Protocol;
using Deribad.Tests.Support;

namespace Deribad.Tests.Alerts;

[TestClass]
public sealed class NotifierTests : DirectoryTest
{
    [TestMethod]
    public async Task A_program_recipient_is_run_with_the_arguments_of_SmokePing()
    {
        string program = WriteProgram("hook", $"""
            #!/bin/sh
            printf '%s\n' "$@" > "{PathOf("arguments")}"
            """);

        Notification notification = TestData.Notification();
        Assert.IsNull(await DeliverToProgramAsync(program, notification));
        Assert.AreSequenceEqual(notification.ProgramArguments, File.ReadAllLines(PathOf("arguments")));
    }

    [TestMethod]
    public async Task A_program_receives_an_environment_variable_only_with_a_test_notification()
    {
        string program = WriteProgram("hook", $"""
            #!/bin/sh
            printf '%s|' "$DERIBA_ALERT_TEST" >> "{PathOf("variable")}"
            """);

        Assert.IsNull(await DeliverToProgramAsync(program, TestData.Notification()));
        Assert.IsNull(await DeliverToProgramAsync(program, TestData.Notification() with { IsTest = true }));
        Assert.AreEqual("|1|", File.ReadAllText(PathOf("variable")));
    }

    [TestMethod]
    public async Task A_program_gets_an_empty_standard_input_instead_of_the_one_of_the_recorder()
    {
        string program = WriteProgram("reads", $"""
            #!/bin/sh
            cat > "{PathOf("input")}"
            """);

        Assert.IsNull(await DeliverToProgramAsync(program, TestData.Notification()));
        Assert.AreEqual("", File.ReadAllText(PathOf("input")));
    }

    [TestMethod]
    public async Task A_failing_program_is_an_error()
    {
        string program = WriteProgram("fails", "#!/bin/sh\necho broken >&2\nexit 3\n");

        Assert.AreEqual(
            $"the program {program} ended with the exit status 3 and printed \"broken\"",
            await DeliverToProgramAsync(program, TestData.Notification()));
    }

    [TestMethod]
    public async Task A_program_that_hangs_is_an_error_after_the_time_limit()
    {
        string program = WriteProgram("hangs", "#!/bin/sh\nexec sleep 30\n");
        var notifier = new Notifier(TestDirectory, notifierProgram: null) { Timeout = TimeSpan.FromMilliseconds(500) };

        Assert.AreEqual(
            $"the program {program} did not end within 500 ms",
            await notifier.DeliverAsync(TestData.Notification(), TestData.ProgramRecipient(program), TestData.Mail));
    }

    [TestMethod]
    public async Task An_email_is_sent_even_if_its_file_disappears_meanwhile()
    {
        // The program moves the directory with the message.
        string sendmail = WriteProgram("sendmail", $"""
            #!/bin/sh
            mv "{PathOf("mail")}" "{PathOf("moved")}"
            """);

        var notifier = new Notifier(PathOf("mail"), notifierProgram: null);
        var mailSettings = new MailSettings { Sender = "deriba@test", SendmailProgram = sendmail };

        Assert.IsNull(await notifier.DeliverAsync(
            TestData.Notification(), TestData.EmailRecipient("ops@example.org"), mailSettings));

        Assert.IsTrue(Directory.Exists(PathOf("moved")));
    }

    [TestMethod]
    public async Task An_email_goes_through_the_sendmail_program()
    {
        string sendmail = WriteProgram("sendmail", $"""
            #!/bin/sh
            cd "{TestDirectory}"
            printf '%s\n' "$*" > arguments
            ls -ld outgoing-mail > directory
            ls -l outgoing-mail > files
            cat > email
            """);

        var notifier = new Notifier(TestDirectory, notifierProgram: null);
        var mailSettings = new MailSettings { Sender = "deriba@test", SendmailProgram = sendmail };
        Recipient recipient = TestData.EmailRecipient("ops@example.org");
        Assert.IsNull(await notifier.DeliverAsync(TestData.Notification(), recipient, mailSettings));

        Assert.AreEqual("-t -i\n", File.ReadAllText(PathOf("arguments")));

        Assert.AreEqual(
            TestData.Notification().ToEmail("deriba@test", "ops@example.org"), File.ReadAllText(PathOf("email")));

        // Only the current user can open the mail directory and read the message file. The file exists until sendmail
        // has read it. Its random name cannot conflict with files that remain from an earlier run of the daemon.
        Assert.StartsWith("drwx------", File.ReadAllText(PathOf("directory")));

        // macOS appends `@` or `+` to the mode for extended attributes and access control lists.
        Assert.MatchesRegex(
            new Regex(@"^-rw-------[@+.]? .*message-[0-9a-f]{32}\.txt$", RegexOptions.Multiline),
            File.ReadAllText(PathOf("files")));

        Assert.IsEmpty(Directory.EnumerateFileSystemEntries(PathOf("outgoing-mail")));
    }

    [TestMethod]
    public void Desktop_notifications_use_osascript_on_macOS_and_quote_the_texts()
    {
        (string program, string[] arguments) = Notifier.DesktopCommand(
            "say \"hi\"", "line one\nback\\slash", isMacOS: true, notifierProgram: null);

        Assert.AreEqual("/usr/bin/osascript", program);

        const string Script = """
            display notification "line one\nback\\slash" with title "say \"hi\""
            """;

        Assert.AreSequenceEqual(["-e", Script], arguments);
    }

    [TestMethod]
    public void Desktop_notifications_use_the_notifier_app_on_macOS_if_it_is_installed()
    {
        string notifierProgram = PathOf("notifier");
        Assert.AreEqual("/usr/bin/osascript", ProgramForDesktop());
        File.WriteAllText(notifierProgram, "");
        Assert.AreEqual(notifierProgram, ProgramForDesktop());

        Assert.AreSequenceEqual(
            ["--title", "title", "--text", "text"],
            Notifier.DesktopCommand("title", "text", isMacOS: true, notifierProgram).Arguments);

        string ProgramForDesktop()
        {
            return Notifier.DesktopCommand("title", "text", isMacOS: true, notifierProgram).Program;
        }
    }

    [TestMethod]
    public void Desktop_notifications_use_notify_send_on_Linux()
    {
        (string program, string[] arguments) = Notifier.DesktopCommand(
            "title", "text", isMacOS: false, notifierProgram: null);

        Assert.AreEqual("notify-send", program);
        Assert.AreSequenceEqual(["--app-name=deriba", "title", "text"], arguments);
    }

    private Task<string?> DeliverToProgramAsync(string program, Notification notification)
    {
        return new Notifier(TestDirectory, notifierProgram: null)
            .DeliverAsync(notification, TestData.ProgramRecipient(program), TestData.Mail);
    }
}
