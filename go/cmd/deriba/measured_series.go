package main

// This file reads the rows for `deriba show` and `deriba export`, either of a target or, with --hop N, of a
// hop on the route to it.

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"time"

	"deriba/internal/chart"
	"deriba/internal/config"
	"deriba/internal/history"
	"deriba/internal/icmp"
	"deriba/internal/textfmt"
	"deriba/internal/timeline"
)

// parseHopNumber returns the value of the option --hop, or 0 if the option is not given. Routes have at most
// icmp.DefaultTimeToLive hops.
func parseHopNumber(text string) (int, *usageProblem) {
	if text == "" {
		return 0, nil
	}
	hopNumber, err := strconv.Atoi(text)
	if err != nil || hopNumber < 1 || hopNumber > icmp.DefaultTimeToLive {
		return 0, newUsageProblem("%q is not a valid value for --hop. Use a hop number from 1 to %d", text, icmp.DefaultTimeToLive)
	}
	return hopNumber, nil
}

type seriesSelection struct {
	// hopNumber is 0 for the target itself.
	hopNumber int
	window    timeWindow
	// rowCount is the maximum number of rows.
	rowCount int
}

// measuredSeries contains the rows of a target or a hop.
type measuredSeries struct {
	// target contains the host, the probe and the pace that were in effect during the time of the rows.
	target *config.TargetSection
	// hopNumber is 0 for the target itself.
	hopNumber int
	// hopAddresses contains the addresses from which the hop responded at the end of the window. It is empty for
	// the target itself.
	hopAddresses []string
	// routerChange is the latest change of the router at the hop. It is nil if the router did not change within
	// the window, and for the target itself.
	routerChange *routeChange
	// part is the part of the window that the rows cover.
	part comparablePart
	// series contains at least one row.
	series history.Series
	// marks contains the events during the time of the rows.
	marks []timeline.Mark
}

// readMeasuredSeries returns a *noMeasurementsYet error if the target has never been measured.
func readMeasuredSeries(invocation *invocation, configuration *config.Configuration, target *config.TargetSection, selection seriesSelection) (measuredSeries, error) {
	ways, err := readMeasurementWays(configuration, selection.window.start)
	if err != nil {
		return measuredSeries{}, err
	}
	part := ways.comparablePart(target.Identifier, selection.window)
	var measured measuredSeries
	if selection.hopNumber == 0 {
		measured, err = readTargetSeries(configuration, target, part, selection)
	} else {
		measured, err = readHopSeries(invocation, configuration, target, ways, selection)
	}
	if err != nil {
		return measuredSeries{}, err
	}
	if len(measured.series.Rows) == 0 {
		return measuredSeries{}, explainMissingRows(measured, time.Now())
	}
	measured.marks = readTimeline(invocation, measured.startedAt().Unix(), measured.endedAt().Unix())
	return measured, nil
}

func readTargetSeries(configuration *config.Configuration, target *config.TargetSection, part comparablePart, selection seriesSelection) (measuredSeries, error) {
	err := checkTargetIsMeasured(target)
	if err != nil {
		return measuredSeries{}, err
	}
	series, err := openHistory(configuration).ReadTarget(target.Identifier, part.window.inRows(selection.rowCount), time.Now())
	if err != nil {
		return measuredSeries{}, explainMissingHistory(target.Identifier, err)
	}
	return measuredSeries{
		target:       part.measuredTarget(target),
		hopAddresses: []string{},
		part:         part,
		series:       series,
	}, nil
}

func readHopSeries(invocation *invocation, configuration *config.Configuration, target *config.TargetSection, ways measurementWays, selection seriesSelection) (measuredSeries, error) {
	part := ways.comparablePart(target.Identifier, selection.window)
	routes, err := readRoutes(invocation, configuration, target, part.window.start)
	if err != nil {
		return measuredSeries{}, err
	}
	series, err := openHistory(configuration).ReadRouter(target.Identifier, selection.hopNumber, part.window.inRows(selection.rowCount), time.Now())
	if errors.Is(err, os.ErrNotExist) {
		return measuredSeries{}, fmt.Errorf("the router at hop %d along the path to %s has never responded. Run `deriba hops %s` to list the routers that respond",
			selection.hopNumber, target.Identifier, target.Identifier)
	}
	if err != nil {
		return measuredSeries{}, err
	}
	route, _ := routeAt(routes, part.window.end)
	return measuredSeries{
		target:       part.measuredTarget(target),
		hopNumber:    selection.hopNumber,
		hopAddresses: addressesOfHop(route, selection.hopNumber),
		routerChange: latestRouterChange(routes, ways.recorded.Networks, part, selection.hopNumber),
		part:         part,
		series:       series,
	}, nil
}

func (measured measuredSeries) startedAt() time.Time {
	return measured.series.Rows[0].StartedAt
}

func (measured measuredSeries) endedAt() time.Time {
	return measured.series.Rows[len(measured.series.Rows)-1].StartedAt.Add(measured.series.RowLength)
}

// firstDataEnd returns the end of the first row with measurements. It also returns true if this row ends
// after the window, which means that the window does not contain a complete row yet.
func (measured measuredSeries) firstDataEnd() (time.Time, bool) {
	dataStartedAt := measured.series.DataStartedAt
	rowLength := measured.series.RowLength
	endedAt := dataStartedAt.Truncate(rowLength).Add(rowLength)
	windowEnd := measured.part.window.end
	return endedAt, dataStartedAt.Before(windowEnd) && endedAt.After(windowEnd)
}

// dataStart returns the start of the measurements if it lies within the window, and nil otherwise.
func (window timeWindow) dataStart(dataStartedAt time.Time) *int64 {
	if !dataStartedAt.After(window.start) || !dataStartedAt.Before(window.end) {
		return nil
	}
	unixSeconds := dataStartedAt.Unix()
	return &unixSeconds
}

// name returns the identifier of the target, or a text such as "the router at hop 2 along the path to
// Internet.Cloudflare".
func (measured measuredSeries) name() string {
	if measured.hopNumber == 0 {
		return measured.target.Identifier
	}
	return fmt.Sprintf("the router at hop %d along the path to %s", measured.hopNumber, measured.target.Identifier)
}

// notes returns notes about rows that belong to an earlier configuration of the target or to an earlier
// router.
func (measured measuredSeries) notes() []string {
	notes := describeOtherMeasurements([]comparablePart{measured.part})
	if measured.routerChange != nil {
		notes = append(notes, measured.routerChange.describe(fmt.Sprintf("The router at hop %d", measured.hopNumber))+
			" The measurements before this change include those of another router.")
	}
	return notes
}

func (measured measuredSeries) chartSubject() chart.Subject {
	target := measured.target
	subject := chart.Subject{
		Title:     target.Identifier,
		Host:      target.Host,
		Noun:      "target",
		ProbeName: target.ProbeName,
		Interval:  target.Pace.Interval,
		Series:    measured.series,
		Timeline:  measured.marks,
	}
	if target.Title != target.Name {
		subject.Title += ", " + target.Title
	}
	if measured.hopNumber > 0 {
		subject.Title = fmt.Sprintf("%s, router at hop %d", target.Identifier, measured.hopNumber)
		subject.Host = textfmt.JoinWithConjunction(measured.hopAddresses, "and")
		subject.Noun = "router"
		subject.Interval = target.Pace.RouteInterval
	}
	return subject
}
