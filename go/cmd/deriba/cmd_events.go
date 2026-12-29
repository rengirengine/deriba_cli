package main

// `deriba events` prints the events of the event log.

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"deriba/internal/config"
	"deriba/internal/jsonvalue"
	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

const eventsUsage = `usage: deriba events [--last SPAN | --after NUMBER] [--target TARGET]
                     [--kind KIND] [--follow] [--json]

The recorder, which measures your connection in the background, also stores
events, such as alerts, network changes, sleep periods of the computer and
restarts of the recorder. Use deriba events to list them from the oldest to the
latest, even while the recorder is not running.

options:
  --last SPAN      list the events of this time span, such as 90m or 7d (default
                   24h)
  --after NUMBER   list the events whose event_number (see --json) is higher
                   than NUMBER, or all events if NUMBER is higher than the
                   latest event_number
  --target TARGET  list the events of this target, such as Internet.Quad9,
                   Internet/Quad9 or quad9
  --kind KIND      list the events of this kind, such as alert_raised, or of all
                   kinds that begin with this word, such as alert. Separate
                   multiple kinds with commas, or repeat --kind.
  --follow         also print new events until you press Ctrl-C
  --json           print the events as JSON (one object per line with --follow)

Run ` + "`deriba help wiki api`" + ` to see the names of all kinds. When the event log
reaches 4 MiB, the recorder renames it to events.jsonl.1 and begins a new file.
Deriba lists the events of both files.`

// followPollInterval is the time between two reads of the event log with --follow. Tests shorten it.
var followPollInterval = time.Second

// eventKinds contains the values of event_kind that the daemon records (see wiki/api.md). --kind accepts them
// and also their first words, such as alert.
var eventKinds = []string{
	"daemon_started", "daemon_stopped", "configuration_warning", "configuration_reloaded",
	"configuration_reload_failed", "alert_raised", "alert_cleared", "alert_matched", "notification_failed",
	"computer_woke", "network_changed", "alerts_not_evaluated", "alert_state_not_restored",
	"alert_state_not_saved", "events_not_written", "worker_exited", "alert_tested", "storage_failed",
	"measuring_failed", "vpn_connected", "vpn_disconnected", "wifi_roamed", "wifi_channel_changed",
	"load_test", "note", "repair",
}

// eventKindColumnWidth is the length of the longest entry in eventKinds.
var eventKindColumnWidth = len(slices.MaxFunc(eventKinds, func(first string, second string) int {
	return len(first) - len(second)
}))

type eventsOptions struct {
	lastSpanSeconds int64
	after           *int64 // nil without --after. It replaces the last span.
	filter          eventFilter
	follow          bool
	outputJSON      bool
}

// eventFilter selects events by target and kind. The zero value selects all events.
type eventFilter struct {
	// targetQuery is the value of --target. If it is empty, events without a target are also selected.
	targetQuery string
	// kinds contains the values of --kind (see kindMatches).
	kinds []string
}

// eventTargetMatches returns true if targetQuery is the whole identifier of the target or its last parts,
// such as Quad9 for Internet.Quad9. Both arguments must be lowercase, and the query must use dots. The
// configuration is not read, because events can belong to targets that were removed from it.
func eventTargetMatches(targetIdentifier string, targetQuery string) bool {
	return targetIdentifier == targetQuery || strings.HasSuffix(targetIdentifier, "."+targetQuery)
}

// normalizeEventTargetQuery converts the value of --target to the form that eventTargetMatches requires. Like
// `deriba show`, it accepts slashes instead of dots and ignores letter case.
func normalizeEventTargetQuery(query string) string {
	return strings.ToLower(strings.Trim(strings.ReplaceAll(strings.TrimSpace(query), "/", "."), "."))
}

func (filter eventFilter) matches(event map[string]any) bool {
	if filter.targetQuery != "" {
		targetIdentifier, _ := event["target_identifier"].(string)
		if !eventTargetMatches(strings.ToLower(targetIdentifier), normalizeEventTargetQuery(filter.targetQuery)) {
			return false
		}
	}
	if len(filter.kinds) == 0 {
		return true
	}
	eventKind, _ := event["event_kind"].(string)
	return slices.ContainsFunc(filter.kinds, func(kind string) bool {
		return kindMatches(kind, eventKind)
	})
}

// describe returns the options of the filter, for example "--target Quad9 and --kind alert". The result is
// empty if the filter selects all events.
func (filter eventFilter) describe() string {
	var options []string
	if filter.targetQuery != "" {
		options = append(options, "--target "+filter.targetQuery)
	}
	if len(filter.kinds) > 0 {
		options = append(options, "--kind "+strings.Join(filter.kinds, ","))
	}
	return strings.Join(options, " and ")
}

// kindMatches returns true if eventKind is kind or starts with kind and an underscore.
func kindMatches(kind string, eventKind string) bool {
	return eventKind == kind || strings.HasPrefix(eventKind, kind+"_")
}

func (filter eventFilter) selectEvents(events []map[string]any) []map[string]any {
	selected := []map[string]any{}
	for _, event := range events {
		if filter.matches(event) {
			selected = append(selected, event)
		}
	}
	return selected
}

// eventsDocument is the JSON document of `deriba events --json`. The events do not have a fixed type, because
// their fields depend on the kind of event.
type eventsDocument struct {
	Events []map[string]any `json:"events"`
	// EventsAreMissing is nil without --after.
	EventsAreMissing *bool `json:"events_are_missing,omitempty"`
	// LastEventNumber is the last number in the event log, regardless of --kind and --target. It is nil if the
	// log does not contain numbers.
	LastEventNumber *int64 `json:"last_event_number"`
}

// missingEventsLine is the line that `deriba events --follow --json` prints before the events that follow
// missing ones.
type missingEventsLine struct {
	EventsAreMissing bool `json:"events_are_missing"`
}

func runEvents(invocation *invocation, arguments []string) int {
	options, problem := parseEventsOptions(arguments)
	if problem != nil {
		return printUsageProblem(invocation, eventsUsage, problem)
	}
	return listEvents(invocation, options, nil)
}

// listEvents prints the selected events. With --follow, it then prints new events until stop is closed.
func listEvents(invocation *invocation, options eventsOptions, stop <-chan struct{}) int {
	follower := &eventLogFollower{path: invocation.paths.EventLogFile.Path}
	defer follower.close()
	events, someAreMissing, err := readRecordedEvents(follower, options)
	logIsMissing := errors.Is(err, os.ErrNotExist)
	if err != nil && !logIsMissing {
		return printFailure(invocation, "%v", err)
	}
	events = options.filter.selectEvents(events)
	if options.outputJSON && !options.follow {
		document := eventsDocument{Events: events, LastEventNumber: jsonvalue.NullWhenZero(follower.lastNumber)}
		if options.after != nil {
			document.EventsAreMissing = &someAreMissing
		}
		return printJSON(invocation, document)
	}
	if logIsMissing && !options.follow {
		printWrapped(invocation, fmt.Sprintf("The event log %s does not exist yet. Run `deriba start` to start the recorder, which creates this file.", follower.path))
		return exitSuccess
	}
	if someAreMissing {
		printThatEventsAreMissing(invocation, *options.after, options.outputJSON)
	}
	if options.follow {
		return followEvents(invocation, follower, events, options, stop)
	}
	printEvents(invocation, events, options)
	return exitSuccess
}

// readRecordedEvents returns the events of the last span, or those after the number of --after. The second
// result is true if events after this number are missing.
func readRecordedEvents(follower *eventLogFollower, options eventsOptions) ([]map[string]any, bool, error) {
	if options.after != nil {
		return follower.readHistoryAfter(*options.after)
	}
	sinceUnixSeconds := time.Now().Add(-time.Duration(options.lastSpanSeconds) * time.Second).Unix()
	events, err := follower.readHistory(sinceUnixSeconds)
	return events, false, err
}

func parseEventsOptions(arguments []string) (eventsOptions, *usageProblem) {
	flagSet := newFlagSet("events")
	lastSpan := flagSet.String("last", "24h", "")
	after := flagSet.Int64("after", 0, "")
	targetQuery := flagSet.String("target", "", "")
	var kinds stringList
	flagSet.Var(&kinds, "kind", "")
	follow := flagSet.Bool("follow", false, "")
	outputJSON := flagSet.Bool("json", false, "")
	positionals, problem := parseFlags(flagSet, arguments)
	if problem != nil {
		return eventsOptions{}, problem
	}
	if len(positionals) > 0 {
		return eventsOptions{}, newUsageProblem("events does not take positional arguments (%s). Use --target TARGET to list the events of one target", quotedArguments(positionals))
	}
	lastSpanSeconds, err := config.ParseTimeSpan(*lastSpan)
	if err != nil {
		return eventsOptions{}, newUsageProblem("%v", err)
	}
	if *after < 0 {
		return eventsOptions{}, newUsageProblem("%d is not a valid value for --after. Use 0 or a higher number", *after)
	}
	afterIsGiven := optionIsGiven(flagSet, "after")
	if afterIsGiven && optionIsGiven(flagSet, "last") {
		return eventsOptions{}, newUsageProblem("events cannot use --last and --after at the same time. Remove --last or --after")
	}
	kindList, problem := parseEventKinds(kinds)
	if problem != nil {
		return eventsOptions{}, problem
	}
	options := eventsOptions{
		lastSpanSeconds: lastSpanSeconds,
		filter: eventFilter{
			targetQuery: *targetQuery,
			kinds:       kindList,
		},
		follow:     *follow,
		outputJSON: *outputJSON,
	}
	if afterIsGiven {
		options.after = after
	}
	return options, nil
}

// parseEventKinds returns the kinds in the values of --kind. Each value can contain several kinds, separated
// by commas.
func parseEventKinds(values []string) ([]string, *usageProblem) {
	var kinds []string
	for _, value := range values {
		for kind := range strings.SplitSeq(value, ",") {
			kind = strings.TrimSpace(kind)
			if kind == "" {
				continue
			}
			if !isKnownEventKind(kind) {
				return nil, newUsageProblem("unknown event kind %q%s. Run `deriba help wiki api` to see the names of all kinds",
					kind, suggest.DidYouMean(kind, eventKindSpellings()))
			}
			kinds = append(kinds, kind)
		}
	}
	return kinds, nil
}

// eventKindSpellings returns the accepted values of --kind for suggestions: the kinds and their first words,
// such as alert.
func eventKindSpellings() []string {
	spellings := slices.Clone(eventKinds)
	for _, kind := range eventKinds {
		firstWord, _, _ := strings.Cut(kind, "_")
		if !slices.Contains(spellings, firstWord) {
			spellings = append(spellings, firstWord)
		}
	}
	return spellings
}

func isKnownEventKind(kind string) bool {
	return slices.ContainsFunc(eventKinds, func(eventKind string) bool {
		return kindMatches(kind, eventKind)
	})
}

// followEvents prints the events and then each event that the daemon appends to the event log, until stop is
// closed. If stop is nil, the command runs until it is interrupted.
func followEvents(invocation *invocation, follower *eventLogFollower, events []map[string]any,
	options eventsOptions, stop <-chan struct{}) int {
	for _, event := range events {
		printFollowedEvent(invocation, event, options.outputJSON)
	}
	if !options.outputJSON {
		fmt.Fprintf(invocation.stdout, "Deriba is waiting for new events in the event log %s. Press Ctrl-C to end the display.\n", follower.path)
	}
	ticker := time.NewTicker(followPollInterval)
	defer ticker.Stop()
	for {
		lastReadNumber := follower.lastNumber
		newEvents, someAreMissing, err := follower.readNewEvents()
		if err != nil {
			return printFailure(invocation, "%v", err)
		}
		if someAreMissing {
			printThatEventsAreMissing(invocation, lastReadNumber, options.outputJSON)
		}
		for _, event := range options.filter.selectEvents(newEvents) {
			printFollowedEvent(invocation, event, options.outputJSON)
		}
		select {
		case <-stop:
			return exitSuccess
		case <-ticker.C:
		}
	}
}

func printFollowedEvent(invocation *invocation, event map[string]any, outputJSON bool) {
	if outputJSON {
		printJSONLine(invocation, event)
		return
	}
	printEvent(invocation, event)
}

// eventUnixSeconds returns the time of the event. The second result is false if the event does not have a
// time.
func eventUnixSeconds(event map[string]any) (int64, bool) {
	occurredAtUnixSeconds, isNumber := event["occurred_at_unix_seconds"].(float64)
	return int64(occurredAtUnixSeconds), isNumber
}

// eventOccurredBefore returns false if the event does not have a time.
func eventOccurredBefore(event map[string]any, sinceUnixSeconds int64) bool {
	occurredAtUnixSeconds, hasTime := eventUnixSeconds(event)
	return hasTime && occurredAtUnixSeconds < sinceUnixSeconds
}

// printThatEventsAreMissing reports that the log does not contain all events after the number.
func printThatEventsAreMissing(invocation *invocation, after int64, outputJSON bool) {
	if outputJSON {
		printJSONLine(invocation, missingEventsLine{EventsAreMissing: true})
		return
	}
	fmt.Fprintf(invocation.stdout, "The event log no longer contains all events after event number %d.\n", after)
}

func printEvents(invocation *invocation, events []map[string]any, options eventsOptions) {
	for _, event := range events {
		printEvent(invocation, event)
	}
	if len(events) == 0 {
		fmt.Fprintln(invocation.stdout, describeEmptySelection(options))
	}
}

func describeEmptySelection(options eventsOptions) string {
	period := "of the last " + textfmt.Duration(options.lastSpanSeconds)
	if options.after != nil {
		period = fmt.Sprintf("after event number %d", *options.after)
	}
	filter := options.filter.describe()
	if filter == "" {
		return fmt.Sprintf("The event log does not contain any events %s.", period)
	}
	return fmt.Sprintf("The event log does not contain any events %s that match %s.", period, filter)
}

func printEvent(invocation *invocation, event map[string]any) {
	fmt.Fprintf(invocation.stdout, "%s  %-*v  %v\n", eventLocalTime(event), eventKindColumnWidth, event["event_kind"], event["description"])
}

// eventLocalTime returns the local time of the event, or "-" if the event does not have a time.
func eventLocalTime(event map[string]any) string {
	occurredAtUnixSeconds, hasTime := eventUnixSeconds(event)
	if !hasTime {
		return "-"
	}
	return localDateAndTime(occurredAtUnixSeconds)
}
