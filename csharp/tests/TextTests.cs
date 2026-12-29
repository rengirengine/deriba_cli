using System.ComponentModel;
using System.Net.Sockets;

namespace Deribad.Tests;

[TestClass]
public sealed class TextTests
{
    [TestMethod]
    [DataRow("A", "A")]
    [DataRow("A and B", "A", "B")]
    [DataRow("A, B and C", "A", "B", "C")]
    public void The_last_of_several_words_follows_the_word_and(string expected, params string[] words)
    {
        Assert.AreEqual(expected, Text.JoinWithAnd(words));
    }

    [TestMethod]
    [DataRow(0, "0 probes")]
    [DataRow(1, "1 probe")]
    [DataRow(2, "2 probes")]
    public void Counts_have_the_singular_noun_for_one_and_the_plural_noun_otherwise(int count, string expected)
    {
        Assert.AreEqual(expected, Text.DescribeCount(count, "probe", "probes"));
    }

    [TestMethod]
    [DataRow("/Users/ana/.config/deriba/config", "/Users/ana", "~/.config/deriba/config")]
    [DataRow("/Users/ana/x", "/Users/ana/", "~/x")]
    [DataRow("/Users/anabel/x", "/Users/ana", "/Users/anabel/x")]
    [DataRow("/var/db/x", "/Users/ana", "/var/db/x")]
    [DataRow("/x", "/", "/x")]
    [DataRow("/x", null, "/x")]
    public void Paths_in_the_home_directory_start_with_a_tilde(string path, string? homeDirectory, string expected)
    {
        Assert.AreEqual(expected, Text.DescribePath(path, homeDirectory));
    }

    [TestMethod]
    [DataRow("darwin", "macOS")]
    [DataRow("linux", "Linux")]
    [DataRow("freebsd", "freebsd")]
    public void Known_operating_systems_have_their_usual_name(string name, string expected)
    {
        Assert.AreEqual(expected, Text.DescribeOperatingSystem(name));
    }

    // The messages of .NET contain the path and start with a capital letter.
    [TestMethod]
    public void Errors_of_the_operating_system_read_like_the_end_of_a_sentence()
    {
        const int NoSpaceLeft = 28;
        const int NotPermitted = 1;

        Assert.AreEqual("no such file or directory", Text.DescribeError(new FileNotFoundException("'/x' is missing.")));
        Assert.AreEqual("no such file or directory", Text.DescribeError(new DirectoryNotFoundException()));
        Assert.AreEqual("permission denied", Text.DescribeError(new UnauthorizedAccessException()));
        Assert.AreEqual("no space left on device", Text.DescribeError(new IOException("'/x' is full.", NoSpaceLeft)));
        Assert.AreEqual("operation not permitted", Text.DescribeError(new Win32Exception(NotPermitted)));

        Assert.AreEqual(
            "connection refused", Text.DescribeError(new SocketException((int)SocketError.ConnectionRefused)));

        Assert.AreEqual("the pipe is closed", Text.DescribeError(new IOException("The pipe is closed.")));
        Assert.AreEqual("TCP is unavailable", Text.DescribeError(new IOException("TCP is unavailable.")));
    }

    [TestMethod]
    public void An_emoji_that_consists_of_several_code_points_is_one_character()
    {
        Assert.AreEqual(5, Text.CountCharacters("für 👩‍💻"));
    }
}
