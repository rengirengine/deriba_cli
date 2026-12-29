package main

// `deriba records` prints the records of the recorder.

import (
	"fmt"
	"time"

	"deriba/internal/pinglog"
)

const recordsUsage = `usage: deriba records [--after NUMBER] [--follow] [--config FILE]

To copy your measurements to another system, print the records of the recorder,
the background program of Deriba, as lines of JSON. Deriba prints them from the
oldest to the latest, even while the recorder is not running.

The records contain the results of every minute, the periods in which targets
did not respond, the routes, the pauses of the measurements, the corrections of
the clock, and the changes of the network and of the targets. At the beginning
of every hour, the recorder also stores the current network, all targets and the
targets that are not responding in a separate record. It keeps the records of
about the last 7 days, or of a longer time if the computer was off or asleep for
whole hours.

To continue later, your program can specify the record_number of the last line
with --after. If the recorder has already deleted records after this NUMBER,
Deriba prints the line {"records_are_missing":true} in their place. All stored
records follow this line if the files do not contain the record NUMBER.

options:
  --after NUMBER  print the records whose record_number is higher than NUMBER
  --follow        also print new records until you press Ctrl-C
  --config FILE   use this configuration file`

type recordsOptions struct {
	configurationPath string
	after             int64
	follow            bool
}

// missingRecordsLine is printed in place of records that no longer exist.
type missingRecordsLine struct {
	RecordsAreMissing bool `json:"records_are_missing"`
}

func runRecords(invocation *invocation, arguments []string) int {
	options, problem := parseRecordsOptions(invocation, arguments)
	if problem != nil {
		return printUsageProblem(invocation, recordsUsage, problem)
	}
	configuration, err := loadConfiguration(invocation, options.configurationPath)
	if err != nil {
		return printConfigurationError(invocation, err)
	}
	return printRecords(invocation, configuration.General.DataDirectory, options, nil)
}

func parseRecordsOptions(invocation *invocation, arguments []string) (recordsOptions, *usageProblem) {
	flagSet := newFlagSet("records")
	configurationPath := addConfigurationFlag(invocation, flagSet)
	after := flagSet.Int64("after", 0, "")
	follow := flagSet.Bool("follow", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return recordsOptions{}, problem
	}
	if len(positionals) > 0 {
		return recordsOptions{}, newUsageProblem("records does not take positional arguments. Remove %s", quotedArguments(positionals))
	}
	if *after < 0 {
		return recordsOptions{}, newUsageProblem("%d is not a valid value for --after. Use 0 or a higher number", *after)
	}
	return recordsOptions{configurationPath: *configurationPath, after: *after, follow: *follow}, nil
}

// printRecords prints the stored records. With --follow, it also prints new ones until stop is closed, or
// indefinitely if stop is nil.
func printRecords(invocation *invocation, dataDirectory string, options recordsOptions, stop <-chan struct{}) int {
	reader, err := pinglog.NewRecordReader(dataDirectory, options.after)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	defer reader.Close()
	for {
		records, areMissing, err := reader.Read()
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		if areMissing {
			printJSONLine(invocation, missingRecordsLine{RecordsAreMissing: true})
		}
		for _, record := range records {
			fmt.Fprintf(invocation.stdout, "%s\n", record.Text)
		}
		if len(records) > 0 {
			continue
		}
		if !options.follow {
			return exitSuccess
		}
		select {
		case <-stop:
			return exitSuccess
		case <-time.After(followPollInterval):
		}
	}
}
