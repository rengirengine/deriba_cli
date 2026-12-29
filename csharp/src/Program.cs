using System.Runtime.InteropServices;
using Deribad;
using Deribad.Programs;
using Deribad.Services;

const int Failed = 1;
const int WrongUse = 2;

// The scripts that build the packages use this command to check that the program starts.
if (args is ["version"])
{
    Console.WriteLine($"deribad {StatusService.DaemonVersion}");
    return 0;
}

if (args is not ["start"])
{
    return Refuse(
        "the available commands are `deribad start` and `deribad version`. Use `deriba start` to run `deribad start` "
            + "with the required settings",
        WrongUse);
}

DaemonSettings settings;

try
{
    settings = DaemonSettings.FromEnvironment(Environment.GetEnvironmentVariables());
}
catch (StartRefusedException refusal)
{
    return Refuse(refusal.Message, WrongUse);
}

var logger = new LineLogger(Console.OpenStandardOutput());

// The daemon is not disposed, because a signal can still request a stop while the process exits.
var daemon = new Daemon(settings, logger);

// `deriba stop` and the service managers use SIGTERM.
var terminate = PosixSignalRegistration.Create(PosixSignal.SIGTERM, context =>
{
    context.Cancel = true;
    daemon.RequestStop();
});

// When the terminal of `deriba start --foreground` closes, it sends SIGHUP to both the daemon and `deriba`. After
// Ctrl-C, it sends SIGINT to both. By default, the signals would end the daemon before it could record its stop and
// remove its socket. The daemon ignores them, because `deriba` then stops the daemon with SIGTERM.
var hangUp = PosixSignalRegistration.Create(PosixSignal.SIGHUP, Ignore);
var interrupt = PosixSignalRegistration.Create(PosixSignal.SIGINT, Ignore);

int exitStatus = await RunAsync();
ChildProcess.FinishKills();
logger.Close();

// A further signal can arrive until the process has ended. It would end the daemon with a different status if the
// registrations were disposed or collected as garbage.
GC.KeepAlive(terminate);
GC.KeepAlive(hangUp);
GC.KeepAlive(interrupt);
return exitStatus;

async Task<int> RunAsync()
{
    try
    {
        await daemon.StartAsync();
    }
    catch (OperationCanceledException)
    {
        // The daemon was stopped during its start.
        return 0;
    }
    catch (StartRefusedException refusal)
    {
        // The service manager starts the daemon again and again. This line shows the time of each attempt.
        logger.LogError("The recorder could not start: {Reason}.", refusal.Message);
        logger.Close();
        return Refuse(refusal.Message, Failed);
    }
    catch (Exception error)
    {
        logger.LogError(error, "The recorder could not start because of an internal error.");
        logger.Close();

        return Refuse(
            $"the recorder could not start because of an internal error: {(error.InnerException ?? error).Message}",
            Failed);
    }

    return await daemon.RunAsync() ? 0 : Failed;
}

static void Ignore(PosixSignalContext context)
{
    context.Cancel = true;
}

static int Refuse(string message, int exitStatus)
{
    Console.Error.WriteLine($"deribad: {message}");
    return exitStatus;
}
