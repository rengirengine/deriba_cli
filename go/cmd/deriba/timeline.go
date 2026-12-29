package main

// This file reads the event log of the daemon and converts the events to timeline marks. `deriba show` and
// `deriba export` draw the marks in their charts, and `deriba outages` lists them next to the outages.

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"deriba/internal/textfmt"
	"deriba/internal/timeline"
)

// readTimeline returns the marks that overlap the window, such as the periods in which the computer slept. If
// the event log exists but cannot be read, it prints a note on standard error and returns no marks, because
// the command is still useful without them.
func readTimeline(invocation *invocation, startUnixSeconds int64, endUnixSeconds int64) []timeline.Mark {
	follower := &eventLogFollower{path: invocation.paths.EventLogFile.Path}
	defer follower.close()
	// Read the entire log, because a period in which the daemon was not running can begin with an event before
	// the window.
	events, err := follower.readHistory(0)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		fmt.Fprintf(invocation.stderr, "deriba: note: the results do not include the events of this time window, because Deriba could not read the event log (%v)\n", err)
		return nil
	}
	marks := timeline.Marks(events, time.Now().Unix())
	return timeline.Overlapping(marks, startUnixSeconds, endUnixSeconds)
}

const maximumPrintedMarks = 8

// printMarks prints a paragraph for each mark, which begins with its time. After maximumPrintedMarks marks,
// it prints only the number of the remaining ones.
func printMarks(invocation *invocation, heading string, marks []timeline.Mark) {
	if len(marks) == 0 {
		return
	}
	fmt.Fprintf(invocation.stdout, "\n%s\n", heading)
	for markIndex, mark := range marks {
		if markIndex == maximumPrintedMarks {
			fmt.Fprintf(invocation.stdout, "  Run `deriba events` to list %s.\n", textfmt.Count(len(marks)-maximumPrintedMarks, "more event"))
			return
		}
		// Indent the following lines to the column of the description.
		prefix := "  " + markTimes(mark) + "  "
		for lineIndex, line := range textfmt.Wrap(mark.Description, 100-len(prefix)) {
			if lineIndex > 0 {
				prefix = strings.Repeat(" ", len(prefix))
			}
			fmt.Fprintln(invocation.stdout, prefix+line)
		}
	}
}

// markTimes returns the time of a momentary event, or the start and the end of a period.
func markTimes(mark timeline.Mark) string {
	if mark.Kind.IsPeriod() && mark.EndUnixSeconds > mark.StartUnixSeconds {
		return localClockTimes(mark.StartUnixSeconds, mark.EndUnixSeconds)
	}
	return localClock(mark.StartUnixSeconds)
}
