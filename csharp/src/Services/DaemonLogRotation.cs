namespace Deribad.Services;

/// <summary>
/// Rotates the daemon log when it exceeds its maximum size. The size is checked once per minute.
///
/// <c>deriba start</c> opens the log in append mode as the standard output and standard error of the daemon. The worker
/// and the .NET runtime also write to it, for example the message of a crash. The daemon cannot redirect this output to
/// a new file. Therefore, the service copies the log to <c>deribad.log.1</c> and truncates the original, as logrotate
/// does with copytruncate. Because of the append mode, the next line is written at the beginning of the empty file.
/// Lines that are written between the copy and the truncation are lost, which takes only milliseconds.
/// </summary>
internal sealed class DaemonLogRotation(string path, ILogger logger) : Service
{
    /// <summary>The size limit of the log. Tests reduce it.</summary>
    public int MaximumBytes { get; init; } = 4 * 1024 * 1024;

    /// <summary>The time between two checks. Tests shorten it.</summary>
    public TimeSpan CheckInterval { get; init; } = TimeSpan.FromMinutes(1);

    /// <summary>Returns the path of the copy of the previous log.</summary>
    public static string RotatedPathOf(string path)
    {
        return path + ".1";
    }

    protected override async Task ExecuteAsync(CancellationToken stoppingToken)
    {
        using var timer = new PeriodicTimer(CheckInterval);

        do
        {
            RotateIfFull();
        }
        while (await timer.WaitForNextTickAsync(stoppingToken));
    }

    private void RotateIfFull()
    {
        string action = "read the size of the file";

        try
        {
            if (new FileInfo(path).Length <= MaximumBytes)
            {
                return;
            }

            action = "copy and truncate the file";
            string rotatedPath = RotatedPathOf(path);
            File.Copy(path, rotatedPath, overwrite: true);

            // This keeps the inode of the file, to which the standard output of the daemon still refers.
            using (var log = new FileStream(path, FileMode.Open, FileAccess.Write, FileShare.ReadWrite))
            {
                log.SetLength(0);
            }

            logger.LogInformation(
                "The recorder moved the previous lines of this log to {Path}, because the log had reached its " +
                "maximum size.",
                Text.DescribePath(rotatedPath));
        }
        catch (Exception error) when (error is IOException or UnauthorizedAccessException)
        {
            logger.LogWarning(
                "The recorder cannot limit the size of its log, because it cannot {Action} {Path}: {Reason}.",
                action,
                Text.DescribePath(path),
                Text.DescribeError(error));
        }
    }
}
