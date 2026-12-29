using System.Runtime.InteropServices;

// Tests that change the environment of the process or measure short times have the attribute DoNotParallelize.
[assembly: Parallelize(Scope = ExecutionScope.MethodLevel)]

namespace Deribad.Tests.Support;

/// <summary>Prepares the process of the tests.</summary>
[TestClass]
public static class TestSetup
{
    [AssemblyInitialize]
    public static void Initialize(TestContext context)
    {
        // The invented worker is a program of its own. It finds an installation of .NET outside the usual directories
        // only through this variable.
        string runtimeDirectory = RuntimeEnvironment.GetRuntimeDirectory();
        Environment.SetEnvironmentVariable("DOTNET_ROOT", Path.GetFullPath(Path.Combine(runtimeDirectory, "../../..")));
    }
}
