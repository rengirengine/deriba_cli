package main

import (
	"bytes"
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"deriba/internal/chart"
	"deriba/internal/record"
	"deriba/internal/textfmt"
)

const exportUsage = `usage: deriba export TARGET [--format csv|json|svg] [options]

Save measurements as a CSV table, a JSON document or an SVG chart. TARGET is the
name of a server or router in your configuration file, such as
Internet.Cloudflare.

The rows contain the results of one minute or, in long time windows, of longer
periods, because Deriba exports at most 1,000 rows, or 400 for charts. JSON
documents and charts also contain the events, such as sleep periods of the
computer.

options:
  --output FILE    write to FILE instead of standard output
  --format FORMAT  csv, json or svg (not required if the name of FILE ends in
                   .csv, .json or .svg)
  --last SPAN      length of the time window, such as 90m, 7d or 1y (default
                   24h)
  --since TIME     start of the time window, instead of --last
  --until TIME     end of the time window (default now)
  --hop N          export the measurements of the router at hop N along the path
                   to the target. Run ` + "`deriba hops TARGET`" + ` to list the hop
                   numbers.
  --config FILE    use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.`

type exportOptions struct {
	configurationPath string
	targetQuery       string
	format            string
	outputPath        string
	window            timeWindow
	// hopNumber is 0 for the target itself.
	hopNumber int
}

// maximumExportedRows is the limit for CSV and JSON.
const maximumExportedRows = 1000

// maximumChartRows ensures that each row is at least two pixels wide, which is the thickness of the median
// line. The plot of an SVG chart is 800 pixels wide.
const maximumChartRows = 400

func runExport(invocation *invocation, arguments []string) int {
	options, problem := parseExportOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, exportUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	selection := seriesSelection{hopNumber: options.hopNumber, window: options.window, rowCount: maximumExportedRows}
	if options.format == "svg" {
		selection.rowCount = maximumChartRows
	}
	measured, err := readMeasuredSeries(invocation, configuration, target, selection)
	if err != nil {
		return printSeriesFailure(invocation, err)
	}
	for _, note := range measured.notes() {
		fmt.Fprintf(invocation.stderr, "deriba: note: %s\n", note)
	}
	var document bytes.Buffer
	switch options.format {
	case "csv":
		err = writeCSV(&document, newSeriesDocument(measured).Rows)
	case "json":
		err = writeIndentedJSON(&document, newSeriesDocument(measured))
	case "svg":
		err = chart.RenderSVG(&document, measured.chartSubject())
	default:
		panic("invariant: parseExportOptions accepts only the formats in exportFormats, but the format is " + options.format)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	return writeExportedDocument(invocation, options, document.Bytes(), len(measured.series.Rows))
}

func parseExportOptions(invocation *invocation, arguments []string) (exportOptions, *usageProblem) {
	flagSet := newFlagSet("export")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "24h")
	format := flagSet.String("format", "", "")
	outputPath := flagSet.String("output", "", "")
	hopNumberText := flagSet.String("hop", "", "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return exportOptions{}, problem
	}
	if len(positionals) != 1 {
		return exportOptions{}, targetCountProblem(invocation, "export", *configurationPath)
	}
	hopNumber, problem := parseHopNumber(*hopNumberText)
	if problem != nil {
		return exportOptions{}, problem
	}
	exportFormat := *format
	if exportFormat == "" {
		exportFormat = formatOfFileName(*outputPath)
	}
	if exportFormat == "" {
		return exportOptions{}, newUsageProblem("the format of the export is missing. Add --format csv, --format json or --format svg, " +
			"or use an --output file whose name ends in .csv, .json or .svg")
	}
	if !slices.Contains(exportFormats, exportFormat) {
		return exportOptions{}, choiceProblem("--format", exportFormat, exportFormats)
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return exportOptions{}, newUsageProblem("%v", err)
	}
	options := exportOptions{
		configurationPath: *configurationPath,
		targetQuery:       positionals[0],
		format:            exportFormat,
		outputPath:        *outputPath,
		window:            window,
		hopNumber:         hopNumber,
	}
	return options, nil
}

var exportFormats = []string{"csv", "json", "svg"}

// formatOfFileName returns the format for the extension of the file name, or an empty string if the extension
// is unknown.
func formatOfFileName(fileName string) string {
	extension := strings.TrimPrefix(strings.ToLower(filepath.Ext(fileName)), ".")
	if slices.Contains(exportFormats, extension) {
		return extension
	}
	return ""
}

// writeExportedDocument writes to standard output if --output is not given.
func writeExportedDocument(invocation *invocation, options exportOptions, document []byte, rowCount int) int {
	if options.outputPath == "" {
		_, err := invocation.stdout.Write(document)
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		return exitSuccess
	}
	err := os.WriteFile(options.outputPath, document, 0o644)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintf(invocation.stderr, "Deriba saved %s in the %s file %s.\n", textfmt.Count(rowCount, "row"), strings.ToUpper(options.format), options.outputPath)
	return exitSuccess
}

// writeCSV leaves the cells of unknown values empty.
func writeCSV(writer io.Writer, rows []rowDocument) error {
	csvWriter := csv.NewWriter(writer)
	// Ignore the errors of Write, because Error returns them after Flush.
	_ = csvWriter.Write(csvHeader())
	for _, row := range rows {
		_ = csvWriter.Write(csvRow(row))
	}
	csvWriter.Flush()
	return csvWriter.Error()
}

// csvHeader returns the column names, which must match the JSON names of the fields in rowDocument.
func csvHeader() []string {
	header := []string{
		"end_unix_seconds",
		"end_time_iso8601",
		"address",
		"sent",
		"lost",
		"not_sent",
		"measured_seconds",
		"loss_percent",
		"reason",
		"median_milliseconds",
		"jitter_milliseconds",
		"fastest_milliseconds",
		"slowest_milliseconds",
	}
	for columnNumber := 1; columnNumber <= record.DistributionLength; columnNumber++ {
		header = append(header, fmt.Sprintf("distribution_%d_milliseconds", columnNumber))
	}
	return header
}

// csvRow returns the cells in the order of csvHeader.
func csvRow(row rowDocument) []string {
	address := ""
	if row.Address != nil {
		address = *row.Address
	}
	reason := ""
	if row.Reason != nil {
		reason = string(*row.Reason)
	}
	cells := []string{
		csvNumber(&row.EndUnixSeconds),
		row.EndTimeISO8601,
		address,
		strconv.Itoa(row.Sent),
		strconv.Itoa(row.Lost),
		strconv.Itoa(row.NotSent),
		csvNumber(&row.MeasuredSeconds),
		csvNumber(row.LossPercent),
		reason,
		csvNumber(row.MedianMilliseconds),
		csvNumber(row.JitterMilliseconds),
		csvNumber(row.FastestMilliseconds),
		csvNumber(row.SlowestMilliseconds),
	}
	distributionCells := make([]string, record.DistributionLength)
	for index, milliseconds := range row.DistributionMilliseconds {
		distributionCells[index] = csvNumber(&milliseconds)
	}
	return append(cells, distributionCells...)
}

// csvNumber returns the shortest text that represents exactly this number, or an empty cell if value is nil.
func csvNumber(value *float64) string {
	if value == nil {
		return ""
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}
