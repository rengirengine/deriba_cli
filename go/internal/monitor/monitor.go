// Package monitor continuously measures the targets of a configuration and records the results. It connects a
// sampling (package probe) with a recorder (package recorder). It adds the traffic and the Wi-Fi connection
// of each minute and the details of each network.
//
// The goroutine of the sampling must not wait for the disk, because this would delay the next pings. It only
// adds its reports to the inbox. A second goroutine, the loop, writes the reports and owns all other state.
// The exported functions send requests to the loop.
package monitor

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"deriba/internal/link"
	"deriba/internal/probe"
	"deriba/internal/recorder"
)

type Options struct {
	DataDirectory string
	RetroVersion  string
	// HelperProgram reads the Wi-Fi connection and the power source on macOS (see link.ReadComputer).
	HelperProgram string
}

// Monitor measures the targets of one plan at a time. Its methods are safe for concurrent use.
type Monitor struct {
	recorder *recorder.Recorder
	requests chan request
	// stopReading cancels a reading of the computer that is in progress.
	stopReading context.CancelFunc
	// loopEnded is closed after the loop has closed the recorder. closeError then contains the result.
	loopEnded  chan struct{}
	closeError error
	// numberBeforePlan is the number of the last record before the current plan.
	numberBeforePlan atomic.Int64
	// problem is the reason why the latest results could not be stored, or
	// nil.
	problem atomic.Pointer[string]
}

// request switches the loop to another plan. A request without a plan ends the loop.
type request struct {
	plan   *Plan
	result chan error
}

var errClosed = errors.New("the monitor is closed")

const lockRetryInterval = 50 * time.Millisecond

// Open returns a monitor without a plan. It waits while another recorder uses the data directory and returns
// recorder.ErrLocked if ctx ends first.
func Open(ctx context.Context, options Options) (*Monitor, error) {
	for {
		opened, err := recorder.Open(recorder.Options{
			DataDirectory: options.DataDirectory,
			RetroVersion:  options.RetroVersion,
		}, time.Now())
		if err == nil {
			return start(opened, systemOf(options)), nil
		}
		if !errors.Is(err, recorder.ErrLocked) {
			return nil, err
		}
		select {
		case <-time.After(lockRetryInterval):
		case <-ctx.Done():
			return nil, err
		}
	}
}

// system gives the monitor access to the network and to the computer. The tests replace it.
type system struct {
	newSampling  func(plan probe.SamplingPlan) (sampling, error)
	readCounters func(interfaceName string) (link.Counters, error)
	readComputer func(ctx context.Context, interfaceName string) (link.Reading, error)
}

func systemOf(options Options) system {
	return system{
		newSampling: func(plan probe.SamplingPlan) (sampling, error) {
			return probe.NewSampling(plan)
		},
		readCounters: link.ReadCounters,
		readComputer: func(ctx context.Context, interfaceName string) (link.Reading, error) {
			return link.ReadComputer(ctx, interfaceName, options.HelperProgram)
		},
	}
}

func start(opened *recorder.Recorder, system system) *Monitor {
	readingContext, stopReading := context.WithCancel(context.Background())
	monitor := &Monitor{
		recorder:    opened,
		requests:    make(chan request),
		stopReading: stopReading,
		loopEnded:   make(chan struct{}),
	}
	loop := &loop{
		monitor:        monitor,
		system:         system,
		readingContext: readingContext,
		inbox:          newInbox(),
		meter:          newLinkMeter(system.readCounters, time.Now()),
	}
	go loop.run()
	return monitor
}

// Switch replaces the current plan. Targets that both plans measure in the same way continue without a gap.
// If the new plan is invalid, the current one continues.
func (monitor *Monitor) Switch(plan Plan) error {
	result := make(chan error, 1)
	select {
	case monitor.requests <- request{plan: &plan, result: result}:
		return <-result
	case <-monitor.loopEnded:
		return errClosed
	}
}

// Close ends the measurement and returns after all results are stored on the disk.
func (monitor *Monitor) Close() error {
	monitor.stopReading()
	select {
	case monitor.requests <- request{}:
	case <-monitor.loopEnded:
	}
	<-monitor.loopEnded
	return monitor.closeError
}

// Next returns the records after a number, or all records since the start of the current plan if the number
// is nil (see recorder.Recorder.Next).
func (monitor *Monitor) Next(ctx context.Context, after *int64) (recorder.Answer, error) {
	if after == nil {
		return monitor.recorder.Next(ctx, monitor.numberBeforePlan.Load())
	}
	return monitor.recorder.Next(ctx, *after)
}

// Problem returns the reason why the latest results could not be stored, or an
// empty string.
func (monitor *Monitor) Problem() string {
	problem := monitor.problem.Load()
	if problem == nil {
		return ""
	}
	return *problem
}

// setProblem stores only the first of several joined errors, because the others usually have the same cause.
func (monitor *Monitor) setProblem(err error) {
	if err == nil {
		monitor.problem.Store(nil)
		return
	}
	firstLine, _, _ := strings.Cut(err.Error(), "\n")
	monitor.problem.Store(&firstLine)
}
