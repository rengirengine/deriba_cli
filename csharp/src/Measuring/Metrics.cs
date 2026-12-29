using System.Globalization;
using System.Text;
using Deribad.Alerts;

namespace Deribad.Measuring;

/// <summary>
/// Formats the measurements in the text format of Prometheus for GET /metrics. Prometheus uses seconds and ratios
/// instead of milliseconds and percentages. Unknown values are omitted, such as the median round-trip time of a minute
/// in which all pings were lost.
/// </summary>
internal static class Metrics
{
    /// <summary>Returns the measurements and the active alerts as metrics.</summary>
    public static string Render(
        MeasurementState measurements, IReadOnlyDictionary<string, IReadOnlyList<ActiveAlert>> activeAlerts)
    {
        var text = new StringBuilder();

        // Adds a metric with one sample for each target that has results.
        void AddTargetMetric(
            string name, string type, string help, Func<TargetStatus, double?> readValue, bool isCount = false)
        {
            AddHeader(text, name, type, help);

            foreach (TargetStatus status in measurements.TargetStatuses.Where(status => status.LastMinute is not null))
            {
                string labels = $"{{target=\"{Escape(status.Target.TargetIdentifier)}\"}}";
                AddSample(text, name, labels, readValue(status), isCount);
            }
        }

        AddTargetMetric(
            "deriba_median_round_trip_time_seconds",
            "gauge",
            "Median round-trip time to the target in the latest measured minute, in seconds.",
            status => status.LastMinute!.MedianMilliseconds / 1000);

        AddTargetMetric(
            "deriba_jitter_seconds",
            "gauge",
            "Mean difference between two consecutive round-trip times to the target in the latest measured minute, in seconds.",
            status => status.LastMinute!.JitterMilliseconds / 1000);

        AddTargetMetric(
            "deriba_packet_loss_ratio",
            "gauge",
            "Share of the latest measured minute in which the pings to the target were lost, from 0 to 1.",
            status => status.LastMinute!.LossPercent / 100);

        AddTargetMetric(
            "deriba_pings_total",
            "counter",
            "Pings to the target since the start of the recorder, including those that could not leave the computer.",
            status => status.PingCount,
            isCount: true);

        AddTargetMetric(
            "deriba_pings_lost_total",
            "counter",
            "Lost pings to the target since the start of the recorder, including those that could not leave the computer.",
            status => status.LostPingCount,
            isCount: true);

        const string MeasuredUntil = "deriba_measured_until_timestamp_seconds";
        AddHeader(text, MeasuredUntil, "gauge", "Unix time in seconds at the end of the latest measured minute.");
        AddSample(text, MeasuredUntil, "", measurements.MeasuredUntilUnixSeconds, isCount: true);

        const string AlertActive = "deriba_alert_active";
        AddHeader(text, AlertActive, "gauge", "The value is 1 while the alert of the target is active.");

        foreach (TargetStatus status in measurements.TargetStatuses)
        {
            string targetIdentifier = status.Target.TargetIdentifier;

            foreach (ActiveAlert alert in activeAlerts.GetValueOrDefault(targetIdentifier) ?? [])
            {
                AddSample(
                    text,
                    AlertActive,
                    $"{{target=\"{Escape(targetIdentifier)}\",alert=\"{Escape(alert.AlertName)}\"}}",
                    1,
                    isCount: true);
            }
        }

        return text.ToString();
    }

    private static void AddHeader(StringBuilder text, string name, string type, string help)
    {
        text.Append(CultureInfo.InvariantCulture, $"# HELP {name} {help}\n# TYPE {name} {type}\n");
    }

    // Measured values always have a decimal point, for example "1.0". Counts and times are whole numbers.
    private static void AddSample(StringBuilder text, string name, string labels, double? value, bool isCount)
    {
        if (value is not { } number)
        {
            return;
        }

        string format = isCount ? "0" : "0.0##############";
        string formatted = number.ToString(format, CultureInfo.InvariantCulture);
        text.Append(CultureInfo.InvariantCulture, $"{name}{labels} {formatted}\n");
    }

    // The text format requires that backslashes, double quotes and line breaks are escaped. The configuration does not
    // currently permit these characters in target identifiers and alert names.
    private static string Escape(string value)
    {
        return value.Replace("\\", "\\\\", StringComparison.Ordinal)
            .Replace("\"", "\\\"", StringComparison.Ordinal)
            .Replace("\n", "\\n", StringComparison.Ordinal);
    }
}
