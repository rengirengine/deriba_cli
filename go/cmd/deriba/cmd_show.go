package main

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"deriba/internal/chart"
	"deriba/internal/textfmt"
)

const showUsage = `usage: deriba show TARGET [options]

Draw a chart of the round-trip times and the packet loss to see when the
connection to a server became slow or unreliable. TARGET is the name of a server
or router in your configuration file, such as Internet.Cloudflare, or the last
part of this name.

The heavy line represents the median round-trip time in a color that indicates
the packet loss. The shading around the line is darker where more pings had
similar round-trip times. Digits below the time axis indicate the highest packet
loss in steps of 5%, while letters mark events, such as the sleep of the
computer (z), a change of the network (n) or a note (*).

options:
  --last SPAN    length of the time window, such as 90m, 2d, 1w or 1y (default
                 3h)
  --since TIME   start of the time window, instead of --last
  --until TIME   end of the time window (default now)
  --hop N        draw the chart of the router at hop N along the path to the
                 target. Run ` + "`deriba hops TARGET`" + ` to list the hop numbers.
  --width N      number of columns of the plot (by default, the width of the
                 window minus 16, or 72 if the output is not a terminal)
  --height N     approximate number of lines of the plot (default 12)
  --color MODE   auto (default), always or never. With auto, Deriba uses colors
                 in a terminal unless the environment variable NO_COLOR is set.
  --config FILE  use this configuration file

TIME is a time within the last 24 hours (14:00), a date (2024-12-05) or a date
with a time ("2024-12-05 14:00"). Enter today or yesterday for the beginning of
these days, or 2d for the time two days ago.

Run ` + "`deriba export TARGET`" + ` to save the chart or the measurements as a file.`

type showOptions struct {
	configurationPath string
	targetQuery       string
	window            timeWindow
	// hopNumber is 0 for the target itself.
	hopNumber    int
	widthColumns int
	heightLines  int
	colorMode    chart.ColorMode
}

func runShow(invocation *invocation, arguments []string) int {
	options, problem := parseShowOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, showUsage, problem)
	}
	configuration, target, status := openTarget(invocation, options.configurationPath, options.targetQuery)
	if status != exitSuccess {
		return status
	}
	selection := seriesSelection{hopNumber: options.hopNumber, window: options.window, rowCount: options.widthColumns}
	measured, err := readMeasuredSeries(invocation, configuration, target, selection)
	if err != nil {
		return printSeriesFailure(invocation, err)
	}
	firstDataEndedAt, isWaiting := measured.firstDataEnd()
	if isWaiting {
		printFirstDataEnd(invocation, measured, firstDataEndedAt)
		return exitSuccess
	}
	terminalOptions := chart.TerminalOptions{
		Width:            options.widthColumns,
		Height:           options.heightLines,
		Color:            options.colorMode,
		OutputIsTerminal: isTerminal(invocation.stdout),
	}
	err = chart.RenderTerminal(invocation.stdout, measured.chartSubject(), terminalOptions)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	for _, note := range measured.notes() {
		printWrapped(invocation, note)
	}
	return exitSuccess
}

func printFirstDataEnd(invocation *invocation, measured measuredSeries, firstDataEndedAt time.Time) {
	printWrapped(invocation, fmt.Sprintf("The recorder began to measure %s at %s. "+
		"Deriba can draw a chart of this time window from %s on, because it summarizes the measurements in periods of %s. "+
		"Use a shorter time window, such as `--last 10m`, to see the measurements sooner.",
		measured.name(), localClock(measured.series.DataStartedAt.Unix()),
		localClock(firstDataEndedAt.Unix()), textfmt.Duration(int64(measured.series.RowLength/time.Second))))
}

func parseShowOptions(invocation *invocation, arguments []string) (showOptions, *usageProblem) {
	flagSet := newFlagSet("show")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	windowFlags := addTimeWindowFlags(flagSet, "3h")
	hopNumberText := flagSet.String("hop", "", "")
	widthColumns := flagSet.Int("width", 0, "")
	heightLines := flagSet.Int("height", 12, "")
	colorModeName := flagSet.String("color", "auto", "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return showOptions{}, problem
	}
	if len(positionals) != 1 {
		return showOptions{}, targetCountProblem(invocation, "show", *configurationPath)
	}
	colorMode, known := parseColorMode(*colorModeName)
	if !known {
		return showOptions{}, choiceProblem("--color", *colorModeName, colorModeNames)
	}
	window, err := windowFlags.resolve(time.Now())
	if err != nil {
		return showOptions{}, newUsageProblem("%v", err)
	}
	hopNumber, problem := parseHopNumber(*hopNumberText)
	if problem != nil {
		return showOptions{}, problem
	}
	options := showOptions{
		configurationPath: *configurationPath,
		targetQuery:       positionals[0],
		window:            window,
		hopNumber:         hopNumber,
		widthColumns:      chartWidthColumns(invocation, *widthColumns),
		heightLines:       *heightLines,
		colorMode:         colorMode,
	}
	return options, nil
}

// chartWidthColumns returns the value of --width. If it is not given, it returns the width of the terminal
// minus 16 columns for the labels on both sides. The environment variable COLUMNS has priority over the
// actual width.
func chartWidthColumns(invocation *invocation, widthFlag int) int {
	if widthFlag > 0 {
		return widthFlag
	}
	terminalColumns, err := strconv.Atoi(invocation.environment("COLUMNS"))
	if file, isFile := invocation.stdout.(*os.File); err != nil && isFile {
		size, sizeErr := readWindowSize(file)
		if sizeErr == nil {
			terminalColumns = size.columns
		}
	}
	if terminalColumns > 30 {
		return terminalColumns - 16
	}
	return 72
}

var colorModeNames = []string{"auto", "always", "never"}

func parseColorMode(name string) (chart.ColorMode, bool) {
	switch name {
	case "auto":
		return chart.ColorAutomatic, true
	case "always":
		return chart.ColorAlways, true
	case "never":
		return chart.ColorNever, true
	}
	return chart.ColorAutomatic, false
}
