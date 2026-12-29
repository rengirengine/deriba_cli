using System.Globalization;
using System.Runtime.InteropServices;
using System.Text.RegularExpressions;

namespace Deribad.Tests;

[TestClass]
public sealed partial class ClockTests
{
    // The daemon measures the time for which the computer was awake, so this clock must pause during sleep.
    // CLOCK_MONOTONIC does this only on Linux. The documentation of .NET does not name the clock, so the test compares
    // the values. They differ only if the computer has slept since it was started.
    [TestMethod]
    public void The_monotonic_clock_is_one_that_stands_still_while_the_computer_sleeps()
    {
        const int UptimeClockOfMacOS = 8;
        const int MonotonicClockOfLinux = 1;
        int expectedClock = OperatingSystem.IsMacOS() ? UptimeClockOfMacOS : MonotonicClockOfLinux;
        Assert.AreEqual(0, ReadClock(expectedClock, out ClockReading reading));

        long expectedMilliseconds = (reading.Seconds * 1_000) + (reading.Nanoseconds / 1_000_000);
        Assert.AreEqual(expectedMilliseconds, Clock.MonotonicMilliseconds, delta: 1_000);
    }

    [TestMethod]
    public void A_minute_starts_at_a_full_minute_of_the_time_of_day()
    {
        Assert.AreEqual(60, Clock.MinuteSeconds);
        Assert.AreEqual(1_700_000_040, Clock.StartOfMinute(1_700_000_099));
        Assert.AreEqual(1_700_000_040, Clock.StartOfMinute(1_700_000_099.9));
        Assert.AreEqual(1_700_000_100, Clock.StartOfMinute(1_700_000_100));
    }

    [TestMethod]
    [DataRow(45, "45 s")]
    [DataRow(60, "1 min")]
    [DataRow(200, "3 min 20 s")]
    [DataRow(3600, "1 h")]
    [DataRow(4320, "1 h 12 min")]
    public void Durations_read_like_people_write_them(int seconds, string description)
    {
        Assert.AreEqual(description, Clock.DescribeDuration(seconds));
    }

    [TestMethod]
    public void The_format_of_the_JSON_fields_is_ISO_8601_in_UTC()
    {
        Assert.AreEqual("2023-11-14T22:15:00Z", Clock.Iso8601(1_700_000_100));
    }

    // The time zone of the test computer is unknown, so the test checks the format and parses the result.
    [TestMethod]
    public void People_read_the_local_time_with_the_offset_from_UTC()
    {
        string localTime = Clock.LocalTime(1_700_000_100);
        Assert.MatchesRegex(new Regex(@"^\d{4}-\d\d-\d\d \d\d:\d\d:00 [+-]\d\d:\d\d$"), localTime);

        DateTimeOffset parsed = DateTimeOffset.Parse(localTime, CultureInfo.InvariantCulture);
        Assert.AreEqual(1_700_000_100, parsed.ToUnixTimeSeconds());
        Assert.AreEqual(TimeZoneInfo.Local.GetUtcOffset(parsed), parsed.Offset);
    }

    [TestMethod]
    public void The_time_of_day_contains_the_date_only_if_it_differs_from_that_of_the_reference_time()
    {
        string localTime = Clock.LocalTime(1_700_000_100);
        string timeOfDay = localTime[11..16];
        Assert.AreEqual(timeOfDay, Clock.LocalTimeOfDay(1_700_000_100, 1_700_000_100));

        Assert.AreEqual(
            $"{timeOfDay} on {localTime[..10]}", Clock.LocalTimeOfDay(1_700_000_100, 1_700_000_100 + 86_400));
    }

    [LibraryImport("libc", EntryPoint = "clock_gettime")]
    private static partial int ReadClock(int clock, out ClockReading reading);

    private record struct ClockReading(long Seconds, long Nanoseconds);
}
