using System.Text;
using Deribad.Tests.Support;
using Microsoft.Extensions.Logging;

namespace Deribad.Tests.Services;

[TestClass]
public sealed class LineLoggerTests
{
    private const string Time = @"\d{4}-\d\d-\d\d \d\d:\d\d:\d\d\.\d{3}";

    [TestMethod]
    public async Task The_recorder_log_receives_lines_again_as_soon_as_it_can_be_written()
    {
        using var output = new Output();
        var logger = new LineLogger(output);
        logger.LogInformation("Before the failure.");
        await Waiting.UntilAsync(() => output.WriteCount == 1);
        output.IsFull = true;
        logger.LogInformation("Lost.");
        logger.LogInformation("Lost as well.");
        await Waiting.UntilAsync(() => output.WriteCount == 3);
        output.IsFull = false;
        logger.LogInformation("After the failure.");
        logger.Close();

        Assert.MatchesRegex(
            $@"^{Time} \[info\] Before the failure\.\n{Time} \[info\] After the failure\.\n$", output.Text);
    }

    // A terminal does not accept output after Ctrl-S. The daemon must still record events and send alerts.
    [TestMethod]
    public async Task A_blocked_output_blocks_neither_the_recorder_nor_its_stop()
    {
        using var output = new Output();
        var logger = new LineLogger(output) { CloseLimit = TimeSpan.FromMilliseconds(100) };
        output.MayContinue.Reset();

        await Task.Run(() =>
        {
            // The logger keeps 1000 waiting lines, and the writer holds one more.
            for (int number = 1; number <= 1100; number++)
            {
                logger.LogInformation("Line {Number}.", number);
            }

            logger.Close();
        }).WaitAsync(Waiting.Limit);

        Assert.AreEqual("", output.Text);
        output.MayContinue.Set();
        await Waiting.UntilAsync(() => output.Text.Contains("Line 1000.", StringComparison.Ordinal));
        Assert.StartsWith("Line 1.", output.Text[(output.Text.IndexOf(']', StringComparison.Ordinal) + 2)..]);
        Assert.DoesNotContain("Line 1100.", output.Text);
    }

    [TestMethod]
    public void Text_that_is_not_valid_does_not_silence_the_recorder_log()
    {
        using var output = new Output();
        var logger = new LineLogger(output);
        // A single surrogate has no representation in UTF-8.
        logger.LogInformation("The file {Name} is not named in UTF-8.", "Stra\uD800e");
        logger.LogWarning("Two characters: {Text}", "€ü");
        // The braces in a value are not placeholders.
        logger.LogError("The program printed {Output}", "{One} and {");
        logger.LogInformation("The last line.");
        logger.Close();

        Assert.MatchesRegex(
            $@"^{Time} \[info\] The file Stra\uFFFDe is not named in UTF-8\.\n" +
            $@"{Time} \[warning\] Two characters: €ü\n" +
            $@"{Time} \[error\] The program printed \{{One\}} and \{{\n" +
            $@"{Time} \[info\] The last line\.\n$",
            output.Text);
    }

    /// <summary>
    /// Keeps the output in memory. Each write fails while <see cref="IsFull"/> is true, as on a full disk, and blocks
    /// while <see cref="MayContinue"/> is not set.
    /// </summary>
    private sealed class Output : Stream
    {
        private readonly Lock gate = new();
        private readonly StringBuilder text = new();
        private volatile bool isFull;
        private volatile int writeCount;

        public ManualResetEventSlim MayContinue { get; } = new(initialState: true);

        public bool IsFull
        {
            get => isFull;
            set => isFull = value;
        }

        public int WriteCount => writeCount;

        public string Text
        {
            get
            {
                lock (gate)
                {
                    return text.ToString();
                }
            }
        }

        public override bool CanRead => false;

        public override bool CanSeek => false;

        public override bool CanWrite => true;

        public override long Length => throw new NotSupportedException();

        public override long Position
        {
            get => throw new NotSupportedException();
            set => throw new NotSupportedException();
        }

        public override void Write(ReadOnlySpan<byte> buffer)
        {
            MayContinue.Wait();
            bool fails = IsFull;

            lock (gate)
            {
                text.Append(fails ? "" : Encoding.UTF8.GetString(buffer));
            }

            Interlocked.Increment(ref writeCount);

            if (fails)
            {
                throw new IOException("no space left on device");
            }
        }

        public override void Write(byte[] buffer, int offset, int count)
        {
            Write(buffer.AsSpan(offset, count));
        }

        public override void Flush()
        {
        }

        public override int Read(byte[] buffer, int offset, int count)
        {
            throw new NotSupportedException();
        }

        public override long Seek(long offset, SeekOrigin origin)
        {
            throw new NotSupportedException();
        }

        public override void SetLength(long value)
        {
            throw new NotSupportedException();
        }

        protected override void Dispose(bool disposing)
        {
            MayContinue.Dispose();
            base.Dispose(disposing);
        }
    }
}
