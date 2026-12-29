using Deribad.Services;
using Deribad.Tests.Support;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class RepairsTests : DirectoryTest
{
    private readonly TestLog log = new();

    private string ProgramPath => PathOf("deriba");

    [TestMethod]
    public async Task The_program_starts_again_after_an_exit_and_the_log_contains_the_problem_once()
    {
        WriteRepairProgram("exit 3");
        Repairs repairs = await StartRepairsAsync();
        await Waiting.UntilAsync(() => ReadStarts().Length >= 3);
        await repairs.StopAsync();
        Assert.AreSequenceEqual(["tend"], ReadStarts().Distinct());

        Assert.AreSequenceEqual(
            [
                "[warning] Deriba cannot make automatic repairs at the moment, because the command `deriba tend` " +
                "ended with the exit status 3. The recorder starts this command again.",
            ],
            log.Entries);
    }

    [TestMethod]
    public async Task A_missing_program_does_not_stop_the_recorder()
    {
        Repairs repairs = await StartRepairsAsync();
        await Waiting.UntilAsync(() => log.Entries.Count > 0);

        Assert.AreEqual(
            "[warning] Deriba cannot make automatic repairs at the moment, because the command `deriba tend` " +
            "cannot start: no such file or directory. The recorder starts this command again.",
            log.Entries[0]);

        WriteRepairProgram("cat > /dev/null");
        await Waiting.UntilAsync(() => ReadStarts().Length == 1);
        await repairs.StopAsync();
    }

    [TestMethod]
    public async Task The_program_can_restore_the_settings_after_the_end_of_the_recorder()
    {
        WriteRepairProgram($"""
            cat > /dev/null
            sleep 0.1
            echo restored > "{PathOf("restored")}"
            """);

        Repairs repairs = await StartRepairsAsync();
        await Waiting.UntilAsync(() => ReadStarts() is ["tend"]);
        await repairs.StopAsync();
        await Waiting.UntilAsync(() => File.Exists(PathOf("restored")));
    }

    // The script writes its argument to a file at each start.
    private void WriteRepairProgram(string shellCommands)
    {
        WriteProgram("deriba", $"""
            #!/bin/sh
            echo "$1" >> "{PathOf("starts")}"
            {shellCommands}
            """);
    }

    private string[] ReadStarts()
    {
        return File.Exists(PathOf("starts")) ? File.ReadAllLines(PathOf("starts")) : [];
    }

    private async Task<Repairs> StartRepairsAsync()
    {
        var repairs = new Repairs(ProgramPath, log) { FirstPause = TimeSpan.FromMilliseconds(5) };
        await repairs.StartAsync(CancellationToken.None);
        return repairs;
    }
}
