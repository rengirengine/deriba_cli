using System.Globalization;

namespace Deribad;

/// <summary>
/// Reads the clocks and formats times and durations. The wall-clock time advances while the computer sleeps and
/// can jump when NTP corrects it. Therefore, the daemon measures durations with the monotonic clock.
/// </summary>
internal static class Clock
{
    // The worker reads the same variable.
    public const string MinuteVariable = "DERIBA_TEST_MINUTE_SECONDS";

    /// <summary>
    /// The length of a measurement minute in seconds. It is 60 except in tests, which shorten it.
    /// </summary>
    public static int MinuteSeconds
    {
        get
        {
            string? text = Environment.GetEnvironmentVariable(MinuteVariable);
            return string.IsNullOrEmpty(text) ? 60 : int.Parse(text, CultureInfo.InvariantCulture);
        }
    }

    public static long NowUnixSeconds => DateTimeOffset.UtcNow.ToUnixTimeSeconds();

    public static long NowUnixMilliseconds => DateTimeOffset.UtcNow.ToUnixTimeMilliseconds();

    /// <summary>
    /// The monotonic clock. The difference between two readings is the time for which the computer was awake,
    /// because this clock stops during sleep. The timers of .NET use the same clock.
    /// </summary>
    public static long MonotonicMilliseconds => Environment.TickCount64;

    /// <summary>Returns the start of the minute that contains the given time, in Unix seconds.</summary>
    public static long StartOfMinute(double unixSeconds)
    {
        long wholeSeconds = (long)unixSeconds;
        return wholeSeconds - (wholeSeconds % MinuteSeconds);
    }

    /// <summary>Formats a Unix time in seconds as ISO 8601, for example "2026-12-05T18:20:00Z".</summary>
    public static string Iso8601(long unixSeconds)
    {
        return DateTimeOffset.FromUnixTimeSeconds(unixSeconds)
            .ToString("yyyy-MM-ddTHH:mm:ssZ", CultureInfo.InvariantCulture);
    }

    /// <summary>
    /// Formats a Unix time in seconds as local time with the offset from UTC, for example
    /// "2026-12-09 16:27:39 +03:00". Event descriptions, log lines and email use this format. The JSON fields of
    /// the events use ISO 8601 in UTC.
    /// </summary>
    public static string LocalTime(long unixSeconds)
    {
        return ToLocal(DateTimeOffset.FromUnixTimeSeconds(unixSeconds))
            .ToString("yyyy-MM-dd HH:mm:ss zzz", CultureInfo.InvariantCulture);
    }

    /// <summary>
    /// Formats a Unix time in seconds as local time without seconds, for example "16:27". The date is added if it
    /// differs from that of <paramref name="referenceUnixSeconds"/>, as in "16:27 on 2026-12-09".
    /// </summary>
    public static string LocalTimeOfDay(long unixSeconds, long referenceUnixSeconds)
    {
        DateTimeOffset time = ToLocal(DateTimeOffset.FromUnixTimeSeconds(unixSeconds));
        bool isSameDay = time.Date == ToLocal(DateTimeOffset.FromUnixTimeSeconds(referenceUnixSeconds)).Date;
        return time.ToString(isSameDay ? "HH:mm" : "HH:mm 'on' yyyy-MM-dd", CultureInfo.InvariantCulture);
    }

    /// <summary>
    /// Converts a time to the time zone of the operating system. .NET reads the time zone only once. A laptop
    /// changes it while the daemon runs, so it is read again.
    /// </summary>
    public static DateTimeOffset ToLocal(DateTimeOffset time)
    {
        TimeZoneInfo.ClearCachedData();
        return time.ToLocalTime();
    }

    /// <summary>
    /// Formats a duration in seconds for people to read, for example "3 min 20 s" or "1 h 12 min".
    /// </summary>
    public static string DescribeDuration(long seconds)
    {
        return seconds switch
        {
            < 60 => $"{seconds} s",
            < 3600 => Join(seconds / 60, "min", seconds % 60, "s"),
            _ => Join(seconds / 3600, "h", seconds % 3600 / 60, "min"),
        };
    }

    private static string Join(long major, string majorUnit, long minor, string minorUnit)
    {
        return minor == 0 ? $"{major} {majorUnit}" : $"{major} {majorUnit} {minor} {minorUnit}";
    }
}
