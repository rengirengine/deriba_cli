using System.Text.Json.Nodes;
using System.Text.RegularExpressions;

namespace Deribad.Tests.Support;

/// <summary>Reads the examples in wiki/, so that the tests compare them with the behavior of the daemon.</summary>
internal static partial class Documentation
{
    /// <summary>The directory deriba_cli, which contains wiki/ and tests/fixtures.</summary>
    public static string RepositoryDirectory { get; } = FindRepositoryDirectory();

    /// <summary>
    /// Returns the code blocks of a language in a section of a file in wiki/. The section ends at the next heading of
    /// level two or lower. A line that starts with a single # can be a comment in a code block.
    /// </summary>
    public static IReadOnlyList<string> ReadBlocks(string fileName, string heading, string language)
    {
        string text = File.ReadAllText(Path.Combine(RepositoryDirectory, "wiki", fileName));
        string[] parts = text.Split($"\n{heading}\n", 2);
        Assert.HasCount(2, parts, $"{fileName} has no section {heading}");
        string section = NextHeading().Split(parts[1], 2)[0];

        return
        [
            .. Regex.Matches(section, $"^```{language}\n(.*?)^```$", RegexOptions.Multiline | RegexOptions.Singleline)
                .Select(match => match.Groups[1].Value),
        ];
    }

    /// <summary>Returns the JSON examples in a section of a file in wiki/.</summary>
    public static IReadOnlyList<JsonNode> ReadJson(string fileName, string heading)
    {
        return [.. ReadBlocks(fileName, heading, "json").Select(block => JsonNode.Parse(block)!)];
    }

    [GeneratedRegex("^##+ ", RegexOptions.Multiline)]
    private static partial Regex NextHeading();

    private static string FindRepositoryDirectory()
    {
        var directory = new DirectoryInfo(AppContext.BaseDirectory);

        while (!Directory.Exists(Path.Combine(directory!.FullName, "wiki")))
        {
            directory = directory.Parent;
        }

        return directory.FullName;
    }
}
