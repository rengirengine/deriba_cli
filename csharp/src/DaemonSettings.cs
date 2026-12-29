using System.Collections;

namespace Deribad;

/// <summary>
/// The settings of the daemon, which <c>deriba start</c> passes in environment variables.
/// </summary>
internal sealed record DaemonSettings
{
    public required string ConfigurationPath { get; init; }

    public required string DefaultDataDirectory { get; init; }

    public required string DaemonSocketPath { get; init; }

    public required string EventLogPath { get; init; }

    public required string StateDirectory { get; init; }

    public required string WorkerProgram { get; init; }

    /// <summary>
    /// The file to which the output of the daemon goes, or null if it goes to a terminal or to journald. The
    /// daemon rotates only this file.
    /// </summary>
    public string? DaemonLogPath { get; init; }

    /// <summary>The path of the program in the macOS notifier app, or null if the app is not installed.</summary>
    public string? NotifierProgram { get; init; }

    /// <summary>The TCP address of <c>--metrics-address</c>, such as "127.0.0.1:9375", or null.</summary>
    public string? MetricsAddress { get; init; }

    /// <summary>
    /// True on macOS, where the daemon runs <c>deriba tend</c>. Deriba cannot make repairs on Linux.
    /// </summary>
    public bool MakesRepairs { get; init; }

    /// <summary>
    /// Reads the settings from environment variables. Throws a <see cref="StartRefusedException"/> that names the
    /// missing ones.
    /// </summary>
    public static DaemonSettings FromEnvironment(IDictionary environment)
    {
        List<string> missingVariables = [];

        string? ReadOptional(string variable)
        {
            return environment[variable] is string { Length: > 0 } value ? value : null;
        }

        string ReadRequired(string variable)
        {
            string? value = ReadOptional(variable);

            if (value is null)
            {
                missingVariables.Add(variable);
            }

            return value ?? "";
        }

        var settings = new DaemonSettings
        {
            ConfigurationPath = ReadRequired("DERIBA_CONFIG"),
            DefaultDataDirectory = ReadRequired("DERIBA_DEFAULT_DATA_DIRECTORY"),
            DaemonSocketPath = ReadRequired("DERIBA_DAEMON_SOCKET"),
            EventLogPath = ReadRequired("DERIBA_EVENT_LOG"),
            StateDirectory = ReadRequired("DERIBA_STATE_DIRECTORY"),
            WorkerProgram = ReadRequired("DERIBA_WORKER_PROGRAM"),
            DaemonLogPath = ReadOptional("DERIBA_DAEMON_LOG"),
            NotifierProgram = ReadOptional("DERIBA_NOTIFIER_PROGRAM"),
            MetricsAddress = ReadOptional("DERIBA_METRICS_ADDRESS"),
            MakesRepairs = ReadOptional("DERIBA_REPAIRS") == "tend",
        };

        return missingVariables.Count == 0
            ? settings
            : throw new StartRefusedException(DescribeMissingVariables(missingVariables));
    }

    private static string DescribeMissingVariables(List<string> missingVariables)
    {
        return missingVariables.Count == 1
            ? $"the environment variable {missingVariables[0]} is not set. " +
              "Start the recorder with `deriba start`, which sets the variable, or set it yourself"
            : $"the environment variables {Text.JoinWithAnd(missingVariables)} are not set. " +
              "Start the recorder with `deriba start`, which sets the variables, or set them yourself";
    }
}

/// <summary>
/// The daemon cannot start for a reason that the user can correct, for example an invalid configuration. The
/// message has no final period.
/// </summary>
internal sealed class StartRefusedException(string message) : Exception(message);
