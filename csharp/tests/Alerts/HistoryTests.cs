using Deribad.Alerts;
using Deribad.Protocol;
using static Deribad.Tests.Support.TestData;

namespace Deribad.Tests.Alerts;

[TestClass]
public sealed class HistoryTests
{
    private static readonly History Empty = new(Target("A").Method, Capacity: 3);

    [TestMethod]
    public void A_history_keeps_the_newest_minutes_with_the_oldest_first_and_knows_when_it_lost_the_start()
    {
        History full = PutMinutes(Empty, 0, 1, 2);
        Assert.AreSequenceEqual([MinuteStart(0), MinuteStart(1), MinuteStart(2)], StartsOf(full));
        Assert.IsTrue(full.CompleteSinceStart);

        History later = PutMinutes(full, 3);
        Assert.AreSequenceEqual([MinuteStart(1), MinuteStart(2), MinuteStart(3)], StartsOf(later));
        Assert.IsFalse(later.CompleteSinceStart);
    }

    [TestMethod]
    public void A_history_keeps_the_values_that_the_worker_compares_with_the_patterns_and_the_latest_address()
    {
        TargetMinute results = TargetMinute("A", 50) with
        {
            Address = "192.0.2.7",
            NotSent = 5,
            MeasuredSeconds = 45.5,
        };

        History history = Empty.PutMinute(MinuteStart(0), results);
        Assert.AreEqual("192.0.2.7", history.Address);

        var expected = new HistoryMinute
        {
            StartUnixSeconds = MinuteStart(0),
            MeasuredSeconds = 45.5,
            Sent = 60,
            Lost = 30,
            NotSent = 5,
            LossPercent = 50,
            MedianMilliseconds = 12.5,
        };

        Assert.AreSequenceEqual([expected], history.Minutes);
    }

    [TestMethod]
    public void Another_capacity_keeps_the_newest_minutes()
    {
        History history = PutMinutes(Empty, 0, 1, 2);
        History larger = history.WithCapacity(10);
        Assert.AreEqual(10, larger.Capacity);
        Assert.AreSequenceEqual(StartsOf(history), StartsOf(larger));
        Assert.IsTrue(larger.CompleteSinceStart);

        History smaller = history.WithCapacity(2);
        Assert.AreEqual(2, smaller.Capacity);
        Assert.AreSequenceEqual([MinuteStart(1), MinuteStart(2)], StartsOf(smaller));
        Assert.IsFalse(smaller.CompleteSinceStart);
    }

    [TestMethod]
    [DataRow(12, "short", "long")]
    [DataRow(2, "short")]
    public void The_capacity_is_the_largest_number_of_minutes_that_an_alert_of_the_target_needs(
        int expectedCapacity, params string[] alertNames)
    {
        Alert[] alerts =
        [
            Alert("short") with { HistoryMinutesNeeded = 2 },
            Alert("long") with { HistoryMinutesNeeded = 12 },
            Alert("unused") with { HistoryMinutesNeeded = 60 },
        ];

        Assert.AreEqual(expectedCapacity, History.CapacityFor(Target("A") with { AlertNames = alertNames }, alerts));
    }

    private static History PutMinutes(History history, params int[] minuteIndexes)
    {
        return minuteIndexes.Aggregate(
            history, (current, index) => current.PutMinute(MinuteStart(index), TargetMinute("A", 0)));
    }

    private static IEnumerable<long> StartsOf(History history)
    {
        return history.Minutes.Select(minute => minute.StartUnixSeconds);
    }
}
