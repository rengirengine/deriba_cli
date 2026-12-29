using System.Text;
using Deribad.Programs;
using Deribad.Protocol;

namespace Deribad.Alerts;

/// <summary>
/// Delivers a notification to a recipient.
/// <list type="bullet">
/// <item>Desktop notifications use the deriba notifier app on macOS if it is installed, and osascript otherwise. On
/// Linux, they use notify-send.</item>
/// <item>Alert programs receive the same arguments as in SmokePing.</item>
/// <item>Emails are sent with the sendmail program.</item>
/// </list>
/// Each program is killed after a timeout of 60 seconds (see <see cref="ExternalProgram"/>).
/// </summary>
internal sealed class Notifier(string stateDirectory, string? notifierProgram)
{
    private const string NoInput = "/dev/null";
    private const string DefaultSendmailProgram = "/usr/sbin/sendmail";

    private const UnixFileMode PrivateDirectory =
        UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute;

    private const UnixFileMode PrivateFile = UnixFileMode.UserRead | UnixFileMode.UserWrite;

    // The messages that sendmail reads.
    private readonly string mailDirectory = Path.Combine(stateDirectory, "outgoing-mail");

    /// <summary>The time limit of each program. Tests shorten it.</summary>
    public TimeSpan Timeout { get; init; } = TimeSpan.FromSeconds(60);

    /// <summary>
    /// Deletes message files that remain from an earlier run of the daemon, for example after a power failure. The
    /// daemon calls this method before it starts its services, because current deliveries need their files.
    /// </summary>
    public void RemoveOldMessages()
    {
        try
        {
            Directory.Delete(mailDirectory, recursive: true);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            // New messages have different names, and a remaining directory does not prevent their delivery.
        }
    }

    /// <summary>
    /// Delivers the notification to one recipient and waits for the result. Returns an error message, or null after a
    /// success. For test notifications, the program receives the environment variable <c>DERIBA_ALERT_TEST=1</c>.
    /// </summary>
    public Task<string?> DeliverAsync(Notification notification, Recipient recipient, MailSettings mailSettings)
    {
        Dictionary<string, string> environment = notification.IsTest ? new() { ["DERIBA_ALERT_TEST"] = "1" } : [];

        return recipient.RecipientKind switch
        {
            RecipientKind.DesktopNotification => ShowOnDesktopAsync(notification, environment),
            RecipientKind.Email => SendEmailAsync(notification, recipient.EmailAddress, mailSettings, environment),
            _ => ExternalProgram.RunAsync(
                recipient.ProgramPath, notification.ProgramArguments, NoInput, Timeout, environment),
        };
    }

    /// <summary>
    /// Describes a recipient for an event: "the desktop", the email address, or "the program /usr/local/bin/page-me".
    /// Paths in the home directory start with <c>~</c>.
    /// </summary>
    public static string DescribeRecipient(Recipient recipient)
    {
        return recipient.RecipientKind switch
        {
            RecipientKind.DesktopNotification => "the desktop",
            RecipientKind.Email => recipient.EmailAddress,
            _ => "the program " + Text.DescribePath(recipient.ProgramPath),
        };
    }

    /// <summary>
    /// Returns the program and the arguments that display a desktop notification. macOS shows notifications of
    /// osascript under the name Script Editor. The notifier app has its own name and icon, so it is preferred.
    /// </summary>
    public static (string Program, string[] Arguments) DesktopCommand(
        string title, string text, bool isMacOS, string? notifierProgram)
    {
        if (!isMacOS)
        {
            return ("notify-send", ["--app-name=deriba", title, text]);
        }

        return File.Exists(notifierProgram)
            ? (notifierProgram, ["--title", title, "--text", text])
            : ("/usr/bin/osascript",
                ["-e", $"display notification {AppleScriptString(text)} with title {AppleScriptString(title)}"]);
    }

    /// <summary>
    /// Returns the text as an AppleScript string literal with escaped quotes, backslashes and line breaks.
    /// </summary>
    public static string AppleScriptString(string text)
    {
        string escaped = text.Replace("\\", "\\\\", StringComparison.Ordinal)
            .Replace("\"", "\\\"", StringComparison.Ordinal)
            .Replace("\r", "\\r", StringComparison.Ordinal)
            .Replace("\n", "\\n", StringComparison.Ordinal);

        return $"\"{escaped}\"";
    }

    private async Task<string?> ShowOnDesktopAsync(Notification notification, Dictionary<string, string> environment)
    {
        (string program, string[] arguments) = DesktopCommand(
            notification.Title, notification.ShortText, OperatingSystem.IsMacOS(), notifierProgram);

        if (ExternalProgram.Find(program) is not { } programPath)
        {
            // notify-send belongs to libnotify, which is packaged as libnotify-bin on Debian and Ubuntu.
            return program == "notify-send"
                ? "the program notify-send is not installed. Install the package libnotify-bin on Debian or Ubuntu, " +
                  "or libnotify on other distributions"
                : $"the program {program} is not installed";
        }

        return await ExternalProgram.RunAsync(programPath, arguments, NoInput, Timeout, environment);
    }

    private async Task<string?> SendEmailAsync(
        Notification notification, string emailAddress, MailSettings settings, Dictionary<string, string> environment)
    {
        string sender = settings.Sender == "" ? $"deriba@{Environment.MachineName}" : settings.Sender;
        bool usesDefaultProgram = settings.SendmailProgram == "";

        // The name is random, so that it differs from a file of an earlier run. The class RandomNumberGenerator would
        // require OpenSSL on Linux.
        string messagePath = Path.Combine(mailDirectory, $"message-{Guid.NewGuid():N}.txt");

        try
        {
            WritePrivateFile(messagePath, notification.ToEmail(sender, emailAddress));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            return $"cannot write the e-mail to the file {messagePath}: {Text.DescribeError(error)}";
        }

        try
        {
            // With -t, sendmail reads the recipients from the headers. With -i, a line with a single dot does not end
            // the message.
            string? errorMessage = await ExternalProgram.RunAsync(
                usesDefaultProgram ? DefaultSendmailProgram : settings.SendmailProgram,
                ["-t", "-i"],
                messagePath,
                Timeout,
                environment);

            // The default program often fails on laptops, because it requires a configured mail server.
            return errorMessage is not null && usesDefaultProgram
                ? $"{errorMessage}. If this computer does not have a configured mail server, set sendmail in " +
                  "*** General *** to the full path of a program such as msmtp"
                : errorMessage;
        }
        finally
        {
            TryDelete(messagePath);
        }
    }

    // If this fails, the email has still been sent. The next start of the daemon removes old messages.
    private static void TryDelete(string path)
    {
        try
        {
            File.Delete(path);
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
        }
    }

    // Only the current user can read the file and open its directory. CreateNew prevents writing to an existing file or
    // through a symbolic link at this path.
    private void WritePrivateFile(string path, string content)
    {
        Directory.CreateDirectory(mailDirectory, PrivateDirectory);
        File.SetUnixFileMode(mailDirectory, PrivateDirectory);

        using var file = new FileStream(path, new FileStreamOptions
        {
            Mode = FileMode.CreateNew,
            Access = FileAccess.Write,
            UnixCreateMode = PrivateFile,
        });

        file.Write(Encoding.UTF8.GetBytes(content));
    }
}
