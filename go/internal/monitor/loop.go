package monitor

// This file contains the goroutine that starts the samplings and writes their
// reports.

import (
	"context"
	"reflect"
	"time"

	"deriba/internal/pinglog"
	"deriba/internal/probe"
	"deriba/internal/sampler"
)

// batchDelay is the time between the first report and the write. The pings to all targets are sent together,
// and most responses arrive within this time. Thus, the computer wakes only once more for all of them.
const batchDelay = 200 * time.Millisecond

// sampling contains the methods of probe.Sampling that the loop uses. The tests replace it.
type sampling interface {
	Run(ctx context.Context, receive func(probe.SamplingReport))
	SetSaving(isSaving bool)
	KnownAddresses() map[string]string
}

// loop is the state of the goroutine. Other goroutines may use only the monitor and the inbox.
type loop struct {
	monitor *Monitor
	system  system
	// readingContext cancels a reading of the computer that is in progress.
	readingContext context.Context
	inbox          *inbox
	meter          *linkMeter

	// running is nil before the first plan.
	running *runningSampling
	// isSaving is true while the computer saves energy.
	isSaving bool
	// computerReadIn is the start of the latest minute in which the computer was read.
	computerReadIn time.Time
}

// runningSampling is a sampling that runs in its own goroutine.
type runningSampling struct {
	sampling
	plan   Plan
	cancel context.CancelFunc
	// ended is closed when Run returns.
	ended chan struct{}
}

// run handles reports and requests until it receives a request without a plan.
func (loop *loop) run() {
	defer close(loop.monitor.loopEnded)
	var batchIsDue <-chan time.Time
	for {
		select {
		case <-loop.inbox.arrived:
			if batchIsDue == nil {
				batchIsDue = time.After(batchDelay)
			}
		case <-batchIsDue:
			batchIsDue = nil
			loop.writeReports()
		case request := <-loop.monitor.requests:
			if request.plan == nil {
				loop.endSampling()
				loop.monitor.closeError = loop.monitor.recorder.Close()
				return
			}
			request.result <- loop.switchTo(*request.plan)
		}
	}
}

// switchTo replaces the current sampling with the one of another plan.
func (loop *loop) switchTo(plan Plan) error {
	if loop.running != nil && reflect.DeepEqual(plan, loop.running.plan) {
		return nil
	}
	// An invalid plan must not end the current sampling.
	_, err := loop.system.newSampling(plan.sampling)
	if err != nil {
		return err
	}
	samplingPlan := plan.sampling
	if loop.running != nil {
		loop.endSampling()
		samplingPlan = withKnownAddresses(plan.sampling, loop.running.plan.sampling, loop.running.KnownAddresses())
	}
	samplingPlan.IsSaving = loop.isSaving
	next, err := loop.system.newSampling(samplingPlan)
	if err != nil {
		return err
	}
	recorder := loop.monitor.recorder
	loop.monitor.numberBeforePlan.Store(recorder.LastRecordNumber())
	loop.monitor.setProblem(recorder.Start(plan.Targets, time.Now()))
	loop.start(next, plan)
	return nil
}

func (loop *loop) start(next sampling, plan Plan) {
	ctx, cancel := context.WithCancel(context.Background())
	running := &runningSampling{
		sampling: next,
		plan:     plan,
		cancel:   cancel,
		ended:    make(chan struct{}),
	}
	loop.running = running
	go func() {
		defer close(running.ended)
		running.Run(ctx, loop.inbox.add)
	}()
}

// endSampling ends the current sampling and writes its remaining reports.
func (loop *loop) endSampling() {
	if loop.running == nil {
		return
	}
	loop.running.cancel()
	<-loop.running.ended
	loop.writeReports()
}

func (loop *loop) writeReports() {
	reports := loop.inbox.take()
	if len(reports) == 0 {
		return
	}
	now := time.Now()
	batch := pinglog.Batch{Networks: map[sampler.Network]pinglog.NetworkDocument{}}
	finishedReading := loop.meter.read(now)
	if finishedReading != nil {
		batch.LinkReadings = []pinglog.LinkReading{*finishedReading}
	}
	for _, report := range reports {
		batch.Observations = append(batch.Observations, report.Observations...)
		batch.CompleteUntil = report.CompleteUntil
		for _, observation := range report.Observations {
			change, isChange := observation.(sampler.NetworkChange)
			if isChange && report.Network != nil {
				batch.Networks[change.Network] = loop.changeNetwork(*report.Network, now)
			}
		}
	}
	recorder := loop.monitor.recorder
	lastNumber := recorder.LastRecordNumber()
	err := recorder.Receive(batch, now)
	// Without a new record, the success of this batch does not prove that the record files are writable again.
	if err != nil || recorder.LastRecordNumber() > lastNumber {
		loop.monitor.setProblem(err)
	}
	loop.readComputerOncePerMinute(now)
}
