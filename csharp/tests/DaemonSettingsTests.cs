namespace Deribad.Tests;

[TestClass]
public sealed class DaemonSettingsTests
{
    private readonly Dictionary<string, string> environment = new()
    {
        ["DERIBA_CONFIG"] = "/c",
        ["DERIBA_DEFAULT_DATA_DIRECTORY"] = "/d",
        ["DERIBA_DAEMON_SOCKET"] = "/s",
        ["DERIBA_EVENT_LOG"] = "/e",
        ["DERIBA_STATE_DIRECTORY"] = "/state",
        ["DERIBA_WORKER_PROGRAM"] = "/w",
    };

    [TestMethod]
    public void Every_setting_comes_from_its_variable()
    {
        var expected = new DaemonSettings
        {
            ConfigurationPath = "/c",
            DefaultDataDirectory = "/d",
            DaemonSocketPath = "/s",
            EventLogPath = "/e",
            StateDirectory = "/state",
            WorkerProgram = "/w",
            DaemonLogPath = null,
            NotifierProgram = null,
            MetricsAddress = null,
            MakesRepairs = false,
        };

        Assert.AreEqual(expected, DaemonSettings.FromEnvironment(environment));
    }

    [TestMethod]
    public void The_recorder_log_the_notifier_app_the_metrics_address_and_the_repairs_are_optional()
    {
        environment["DERIBA_DAEMON_LOG"] = "/state/deribad.log";
        environment["DERIBA_NOTIFIER_PROGRAM"] = "";
        environment["DERIBA_METRICS_ADDRESS"] = "127.0.0.1:9375";
        environment["DERIBA_REPAIRS"] = "tend";
        DaemonSettings settings = DaemonSettings.FromEnvironment(environment);
        Assert.AreEqual("/state/deribad.log", settings.DaemonLogPath);
        Assert.IsNull(settings.NotifierProgram);
        Assert.AreEqual("127.0.0.1:9375", settings.MetricsAddress);
        Assert.IsTrue(settings.MakesRepairs);
    }

    [TestMethod]
    public void Missing_variables_are_named_with_how_to_start_the_recorder_properly()
    {
        environment.Remove("DERIBA_CONFIG");
        environment.Remove("DERIBA_EVENT_LOG");

        Assert.AreEqual(
            "the environment variables DERIBA_CONFIG and DERIBA_EVENT_LOG are not set. " +
            "Start the recorder with `deriba start`, which sets the variables, or set them yourself",
            Assert.ThrowsExactly<StartRefusedException>(() => DaemonSettings.FromEnvironment(environment)).Message);
    }

    [TestMethod]
    public void An_empty_variable_counts_as_missing()
    {
        environment["DERIBA_CONFIG"] = "";

        Assert.AreEqual(
            "the environment variable DERIBA_CONFIG is not set. " +
            "Start the recorder with `deriba start`, which sets the variable, or set it yourself",
            Assert.ThrowsExactly<StartRefusedException>(() => DaemonSettings.FromEnvironment(environment)).Message);
    }
}
