using System.Text;
using Deribad.Programs;
using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class DaemonLogRotationTests : DirectoryTest, IDisposable
{
    private readonly TestLog log = new();
    private DaemonLogRotation? rotation;

    private string DaemonLogPath => PathOf("deribad.log");

    private string RotatedPath => DaemonLogRotation.RotatedPathOf(DaemonLogPath);

    /// <summary>Ends the service.</summary>
    public void Dispose()
    {
        rotation?.Dispose();
    }

    [TestMethod]
    public async Task A_full_log_is_copied_and_truncated_and_the_output_of_the_recorder_continues_in_it()
    {
        // `deriba start` opens the standard output of the daemon in append mode, as >> does.
        using var recorder = ChildProcess.Start("/bin/sh", ["-c", "exec cat >> \"$0\"", DaemonLogPath]);
        string oldLines = string.Concat(Enumerable.Repeat("old line\n", 200));
        await recorder.Input.WriteAsync(Encoding.UTF8.GetBytes(oldLines));
        await Waiting.UntilAsync(() => File.Exists(DaemonLogPath) && ReadLog().Length == oldLines.Length);

        await StartRotationAsync(maximumBytes: 1_000);
        await Waiting.UntilAsync(() => log.Entries.Count > 0);
        Assert.AreEqual(oldLines, File.ReadAllText(RotatedPath));

        Assert.AreSequenceEqual(
            [
                $"[information] The recorder moved the previous lines of this log to {Text.DescribePath(RotatedPath)}, " +
                "because the log had reached its maximum size.",
            ],
            log.Entries);

        await recorder.Input.WriteAsync("new line\n"u8.ToArray());
        await Waiting.UntilAsync(() => ReadLog() != "");
        // Without append mode, NUL characters would precede the line.
        Assert.AreEqual("new line\n", ReadLog());
    }

    [TestMethod]
    public async Task The_service_checks_the_size_regularly_and_keeps_a_log_that_is_not_full()
    {
        // The log has exactly the maximum size. The service checks it many times before the next line makes it larger.
        File.WriteAllText(DaemonLogPath, string.Concat(Enumerable.Repeat("some line\n", 100)));
        await StartRotationAsync(maximumBytes: 1_000);
        await Task.Delay(50);
        File.AppendAllText(DaemonLogPath, "some line\n");

        await Waiting.UntilAsync(() => ReadLog() == "");
        Assert.HasCount(101, File.ReadAllLines(RotatedPath));
    }

    [TestMethod]
    public async Task A_missing_log_is_reported_and_does_not_end_the_service()
    {
        await StartRotationAsync(maximumBytes: 1_000);
        await Waiting.UntilAsync(() => log.Entries.Count > 0);

        Assert.AreEqual(
            "[warning] The recorder cannot limit the size of its log, because it cannot read the size of the file " +
            $"{Text.DescribePath(DaemonLogPath)}: no such file or directory.",
            log.Entries[0]);

        File.WriteAllText(DaemonLogPath, new string('x', 2_000));
        await Waiting.UntilAsync(() => ReadLog() == "");
        Assert.AreEqual(new string('x', 2_000), File.ReadAllText(RotatedPath));
    }

    [TestMethod]
    public async Task A_log_that_cannot_be_copied_is_reported_and_stays_unchanged()
    {
        File.WriteAllText(DaemonLogPath, new string('x', 2_000));
        Directory.CreateDirectory(RotatedPath);
        await StartRotationAsync(maximumBytes: 1_000);
        await Waiting.UntilAsync(() => log.Entries.Count > 0);

        Assert.StartsWith(
            "[warning] The recorder cannot limit the size of its log, because it cannot copy and truncate the file " +
            $"{Text.DescribePath(DaemonLogPath)}: ",
            log.Entries[0]);

        Assert.HasCount(2_000, ReadLog());
    }

    private async Task StartRotationAsync(int maximumBytes)
    {
        rotation = new DaemonLogRotation(DaemonLogPath, log)
        {
            MaximumBytes = maximumBytes,
            CheckInterval = TimeSpan.FromMilliseconds(1),
        };

        await rotation.StartAsync(CancellationToken.None);
    }

    private string ReadLog()
    {
        return File.ReadAllText(DaemonLogPath);
    }
}
