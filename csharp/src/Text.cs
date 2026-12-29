using System.ComponentModel;
using System.Globalization;
using System.Net.Sockets;
using System.Runtime.InteropServices;

namespace Deribad;

/// <summary>
/// Formats lists, counts, paths and errors for event descriptions, log lines and notifications.
/// </summary>
internal static class Text
{
    /// <summary>Joins words with commas and "and", for example "A and B" or "A, B and C".</summary>
    public static string JoinWithAnd(IReadOnlyList<string> words)
    {
        return words.Count == 1 ? words[0] : $"{string.Join(", ", words.SkipLast(1))} and {words[^1]}";
    }

    /// <summary>
    /// Formats a count with the singular or the plural noun, for example "1 probe" or "2 probes".
    /// </summary>
    public static string DescribeCount(int count, string singularNoun, string pluralNoun)
    {
        return count == 1 ? $"1 {singularNoun}" : $"{count} {pluralNoun}";
    }

    /// <summary>
    /// Formats a path for an event description or a log line. The home directory is abbreviated to "~", as in
    /// "~/.config/deriba/config". The JSON fields of events contain full paths.
    /// </summary>
    public static string DescribePath(string path)
    {
        return DescribePath(path, Environment.GetEnvironmentVariable("HOME"));
    }

    /// <summary>Formats a path with a given home directory.</summary>
    public static string DescribePath(string path, string? homeDirectory)
    {
        if (homeDirectory is null or "" or "/")
        {
            return path;
        }

        string homePrefix = homeDirectory.TrimEnd('/') + "/";
        return path.StartsWith(homePrefix, StringComparison.Ordinal) ? "~/" + path[homePrefix.Length..] : path;
    }

    /// <summary>
    /// Returns the usual name of an operating system. The worker reports the names of Go, for example "darwin".
    /// </summary>
    public static string DescribeOperatingSystem(string name)
    {
        return name switch
        {
            "darwin" => "macOS",
            "linux" => "Linux",
            _ => name,
        };
    }

    /// <summary>
    /// Describes an error of the operating system as the end of a sentence, for example "no space left on
    /// device". The messages of .NET contain the full path, which the texts of the daemon already name.
    /// </summary>
    public static string DescribeError(Exception error)
    {
        string message = error switch
        {
            FileNotFoundException or DirectoryNotFoundException => "no such file or directory",
            UnauthorizedAccessException => "permission denied",
            // The NativeErrorCode of a SocketException is not an error number of the operating system.
            SocketException => error.Message,
            Win32Exception { NativeErrorCode: > 0 } native => Marshal.GetPInvokeErrorMessage(native.NativeErrorCode),
            // On Unix, .NET stores the error number of the operating system in HResult.
            IOException { HResult: > 0 and < 256 } => Marshal.GetPInvokeErrorMessage(error.HResult),
            _ => error.Message.TrimEnd('.'),
        };

        // An abbreviation such as "TCP" remains unchanged.
        bool startsWithWord = message.Length > 1 && char.IsUpper(message[0]) && !char.IsUpper(message[1]);
        return startsWithWord ? char.ToLowerInvariant(message[0]) + message[1..] : message;
    }

    /// <summary>
    /// Returns the number of characters as a person counts them. An emoji can consist of several code points.
    /// </summary>
    public static int CountCharacters(string text)
    {
        return new StringInfo(text).LengthInTextElements;
    }
}
