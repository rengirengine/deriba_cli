package monitor

import (
	"sync"

	"deriba/internal/probe"
)

// inbox contains the reports that the loop has not written yet. Its size is not limited, so that a slow disk
// never delays the pings.
type inbox struct {
	mutex   sync.Mutex
	reports []probe.SamplingReport
	// arrived signals that there are new reports. Its buffer holds a single value.
	arrived chan struct{}
}

func newInbox() *inbox {
	return &inbox{arrived: make(chan struct{}, 1)}
}

func (inbox *inbox) add(report probe.SamplingReport) {
	inbox.mutex.Lock()
	inbox.reports = append(inbox.reports, report)
	inbox.mutex.Unlock()
	select {
	case inbox.arrived <- struct{}{}:
	default:
		// The previous signal has not been received yet.
	}
}

func (inbox *inbox) take() []probe.SamplingReport {
	inbox.mutex.Lock()
	defer inbox.mutex.Unlock()
	taken := inbox.reports
	inbox.reports = nil
	return taken
}
