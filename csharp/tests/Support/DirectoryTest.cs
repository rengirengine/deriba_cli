using System.Runtime.InteropServices;

namespace Deribad.Tests.Support;

/// <summary>A test class whose tests each have their own temporary directory.</summary>
public abstract partial class DirectoryTest
{
    /// <summary>The directory of the test. It is deleted at the end of the test.</summary>
    protected string TestDirectory { get; private set; } = "";

    [TestInitialize]
    public void CreateTestDirectory()
    {
        TestDirectory = Directory.CreateTempSubdirectory("deriba-test-").FullName;
    }

    [TestCleanup]
    public void DeleteTestDirectory()
    {
        Directory.Delete(TestDirectory, recursive: true);
    }

    /// <summary>Returns the path of a file in the directory of the test.</summary>
    protected string PathOf(string name)
    {
        return Path.Combine(TestDirectory, name);
    }

    /// <summary>Writes an executable file to the directory of the test and returns its path.</summary>
    protected string WriteProgram(string name, string text)
    {
        string path = PathOf(name);
        File.WriteAllText(path, text);
        File.SetUnixFileMode(path, UnixFileMode.UserRead | UnixFileMode.UserWrite | UnixFileMode.UserExecute);
        return path;
    }

    /// <summary>Returns whether a process exists.</summary>
    protected static bool IsRunning(int processId)
    {
        return SendSignal(processId, 0) == 0;
    }

    /// <summary>Sends a signal such as "KILL" to a process.</summary>
    protected static void SendSignal(string signal, int processId)
    {
        Assert.IsTrue(TrySendSignal(signal, processId));
    }

    /// <summary>Sends a signal to a process. Returns false if the process has already ended.</summary>
    protected static bool TrySendSignal(string signal, int processId)
    {
        int number = signal switch
        {
            "HUP" => 1,
            "INT" => 2,
            "KILL" => 9,
            "TERM" => 15,
            "STOP" => OperatingSystem.IsMacOS() ? 17 : 19,
            _ => throw new ArgumentOutOfRangeException(nameof(signal)),
        };

        return SendSignal(processId, number) == 0;
    }

    [LibraryImport("libc", EntryPoint = "kill")]
    private static partial int SendSignal(int processId, int signal);
}
