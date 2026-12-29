using Deribad.Services;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class WorkerFailuresTests
{
    private readonly WorkerFailures failures = new(TimeSpan.FromSeconds(1));

    [TestMethod]
    public void The_pause_doubles_from_1_second_to_60_seconds()
    {
        Assert.AreEqual(TimeSpan.FromSeconds(1), WorkerFailures.DefaultFirstPause);

        Assert.AreSequenceEqual(
            [1, 2, 4, 8, 16, 32, 60, 60, 60],
            Enumerable.Range(1, 9).Select(_ => Add("it exited", runningMinutes: 0).PauseSeconds));
    }

    [TestMethod]
    public void Each_problem_is_new_once()
    {
        Assert.IsTrue(Add("it exited", runningMinutes: 0).IsNew);
        Assert.IsTrue(Add("it could not start", runningMinutes: 0).IsNew);
        Assert.IsFalse(Add("it exited", runningMinutes: 4).IsNew);
        Assert.IsFalse(Add("it could not start", runningMinutes: 0).IsNew);
    }

    [TestMethod]
    public void The_pauses_and_the_problems_begin_again_after_a_worker_has_run_for_5_minutes()
    {
        Assert.AreEqual((1, true), Add("it exited", runningMinutes: 0));
        Assert.AreEqual((2, false), Add("it exited", runningMinutes: 0));
        Assert.AreEqual((1, true), Add("it exited", runningMinutes: 5));
        Assert.AreEqual((2, false), Add("it exited", runningMinutes: 0));
    }

    private (double PauseSeconds, bool IsNew) Add(string problem, int runningMinutes)
    {
        (TimeSpan pause, bool isNew) = failures.Add(problem, TimeSpan.FromMinutes(runningMinutes));
        return (pause.TotalSeconds, isNew);
    }
}
