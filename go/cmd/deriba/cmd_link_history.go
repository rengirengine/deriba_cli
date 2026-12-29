package main

// This file contains the part of `deriba link` that summarizes the stored samples of the link.

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strconv"
	"time"

	"deriba/internal/history"
	"deriba/internal/jsonvalue"
	"deriba/internal/link"
	"deriba/internal/minute"
	"deriba/internal/nanstats"
	"deriba/internal/textfmt"
)

type linkHistory struct {
	// series contains at least one row if problem is empty.
	series history.LinkSeries
	// problem explains why there are no samples.
	problem string
}

const maximumLinkRows = 1000

// readLinkHistory reads the stored samples. If they are missing for a common reason, the result contains this
// reason instead of an error, because the command still prints its current reading of the link.
func readLinkHistory(invocation *invocation, options linkOptions) (linkHistory, error) {
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	var missing *missingConfiguration
	if errors.As(err, &missing) {
		return linkHistory{problem: "the recorder has not stored any samples of the link, because the configuration file does not exist. Run `deriba config init` to create it"}, nil
	}
	if err != nil {
		return linkHistory{}, err
	}
	now := time.Now()
	series, err := openHistory(configuration).ReadLink(options.window.inRows(maximumLinkRows), now)
	if errors.Is(err, os.ErrNotExist) {
		return linkHistory{problem: "the recorder, which stores one sample of the link per minute, has not stored any samples yet. Run `deriba status` to check whether it is running"}, nil
	}
	if err != nil {
		return linkHistory{}, err
	}
	if len(series.Rows) == 0 {
		return linkHistory{problem: explainWindowWithoutRows(series.RowLength, options.window.end, now).Error()}, nil
	}
	return linkHistory{series: series}, nil
}

type linkHistoryDocument struct {
	EndUnixSeconds    int64             `json:"end_unix_seconds"`
	ResolutionSeconds int64             `json:"resolution_seconds"`
	Rows              []linkRowDocument `json:"rows"`
	StartUnixSeconds  int64             `json:"start_unix_seconds"`
}

// linkRowDocument contains nil for unknown values.
type linkRowDocument struct {
	EndUnixSeconds int64 `json:"end_unix_seconds"`
	// KnownMinutes is the number of minutes of the row in which the link could be read. The other values are
	// averages of these minutes.
	KnownMinutes                  int                  `json:"known_minutes"`
	NoiseDBm                      *float64             `json:"noise_dbm"`
	ReceivedBitsPerSecond         *float64             `json:"received_bits_per_second"`
	SentBitsPerSecond             *float64             `json:"sent_bits_per_second"`
	SignalDBm                     *float64             `json:"signal_dbm"`
	SignalStrength                *link.SignalStrength `json:"signal_strength"`
	TransmitRateMegabitsPerSecond *float64             `json:"transmit_rate_megabits_per_second"`
	// TunnelShare is the share of the row, from 0 to 1, in which the packets to the internet left through a
	// point-to-point interface, such as that of a VPN.
	TunnelShare *float64 `json:"tunnel_share"`
}

// newLinkHistoryDocument returns nil if there are no samples.
func newLinkHistoryDocument(stored linkHistory) *linkHistoryDocument {
	if stored.problem != "" {
		return nil
	}
	rows := stored.series.Rows
	rowLength := stored.series.RowLength
	document := &linkHistoryDocument{
		EndUnixSeconds:    rows[len(rows)-1].StartedAt.Add(rowLength).Unix(),
		ResolutionSeconds: int64(rowLength / time.Second),
		StartUnixSeconds:  rows[0].StartedAt.Unix(),
	}
	for _, row := range rows {
		document.Rows = append(document.Rows, linkRowDocument{
			EndUnixSeconds:                row.StartedAt.Add(rowLength).Unix(),
			KnownMinutes:                  row.KnownMinutes(),
			NoiseDBm:                      jsonvalue.NullWhenNotFinite(row.NoiseDBm),
			ReceivedBitsPerSecond:         jsonvalue.NullWhenNotFinite(row.ReceivedBitsPerSecond),
			SentBitsPerSecond:             jsonvalue.NullWhenNotFinite(row.SentBitsPerSecond),
			SignalDBm:                     jsonvalue.NullWhenNotFinite(row.SignalDBm),
			SignalStrength:                link.StrengthOfSignal(row.SignalDBm, row.NoiseDBm).Document(),
			TransmitRateMegabitsPerSecond: jsonvalue.NullWhenNotFinite(row.TransmitRateMegabitsPerSecond),
			TunnelShare:                   jsonvalue.NullWhenNotFinite(row.TunnelShare),
		})
	}
	return document
}

var linkHistoryColumns = []textfmt.Column{
	{Title: ""},
	{Title: "latest", AlignRight: true},
	{Title: "average", AlignRight: true},
	{Title: "lowest", AlignRight: true},
	{Title: "highest", AlignRight: true},
}

// printLinkHistory prints the statistics of the stored samples or explains why there are none.
func printLinkHistory(invocation *invocation, window timeWindow, stored linkHistory) {
	fmt.Fprintln(invocation.stdout)
	if stored.problem != "" {
		printWrapped(invocation, "Deriba cannot summarize the earlier values of the link: "+stored.problem+".")
		return
	}
	rows := stored.series.Rows
	rowLength := stored.series.RowLength
	average := history.CombineLinkRows(rows)
	fmt.Fprintf(invocation.stdout, "%s, calculated from averages of %s:\n\n", describeWindow(window), textfmt.Duration(int64(rowLength/time.Second)))
	textfmt.Table(invocation.stdout, linkHistoryColumns, linkHistoryTable(rows, average))
	unknownTime := time.Duration(len(rows))*rowLength - time.Duration(average.KnownMinutes())*minute.Length()
	if unknownTime > 0 {
		fmt.Fprintf(invocation.stdout, "\nDeriba omits %s of this time window, for which the recorder has not stored any values.\n", textfmt.Duration(int64(unknownTime/time.Second)))
	}
}

// linkHistoryTable returns one row for each measured value of the link. The argument average contains the
// averages of the whole window.
func linkHistoryTable(rows []history.LinkRow, average history.LinkRow) [][]string {
	var received, sent, signal, noise, transmitRate, tunnelShare []float64
	for _, row := range rows {
		received = append(received, row.ReceivedBitsPerSecond)
		sent = append(sent, row.SentBitsPerSecond)
		signal = append(signal, row.SignalDBm)
		noise = append(noise, row.NoiseDBm)
		transmitRate = append(transmitRate, row.TransmitRateMegabitsPerSecond)
		tunnelShare = append(tunnelShare, row.TunnelShare)
	}
	return [][]string{
		linkHistoryRow("received", received, average.ReceivedBitsPerSecond, textfmt.BitRate),
		linkHistoryRow("sent", sent, average.SentBitsPerSecond, textfmt.BitRate),
		linkHistoryRow("signal", signal, average.SignalDBm, decibelMilliwattsOrDash),
		linkHistoryRow("noise", noise, average.NoiseDBm, decibelMilliwattsOrDash),
		linkHistoryRow("link rate", transmitRate, average.TransmitRateMegabitsPerSecond, megabitRate),
		linkHistoryRow("VPN or tunnel in use", tunnelShare, average.TunnelShare, shareOrDash),
	}
}

// linkHistoryRow returns the latest known value, the average, the minimum and the maximum of one measured
// value. The caller calculates the average, because the rows can contain different numbers of known minutes.
func linkHistoryRow(name string, values []float64, average float64, format func(float64) string) []string {
	summary := nanstats.Summarize(values)
	latest := math.NaN()
	for _, value := range values {
		if !math.IsNaN(value) {
			latest = value
		}
	}
	// The minimum and the maximum of an empty summary are infinite. The format functions return "-" for them.
	return []string{name, format(latest), format(average), format(summary.Minimum), format(summary.Maximum)}
}

func megabitRate(megabitsPerSecond float64) string {
	return textfmt.BitRate(megabitsPerSecond * 1e6)
}

// shareOrDash formats a share from 0 to 1 as a percentage. It returns "-" for an unknown value.
func shareOrDash(share float64) string {
	if math.IsNaN(share) || math.IsInf(share, 0) {
		return "-"
	}
	return strconv.FormatFloat(100*share, 'f', 0, 64) + "%"
}

func decibelMilliwattsOrDash(decibelMilliwatts float64) string {
	if math.IsNaN(decibelMilliwatts) || math.IsInf(decibelMilliwatts, 0) {
		return "-"
	}
	return fmt.Sprintf("%.0f dBm", decibelMilliwatts)
}
