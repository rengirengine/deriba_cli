package link

import "time"

// Meter measures the throughput of an interface between successive readings of its counters.
type Meter struct {
	interfaceName string
	counters      Counters
	readAt        time.Time
}

// NewMeter takes the first reading of the counters.
func NewMeter(interfaceName string) (*Meter, error) {
	counters, err := ReadCounters(interfaceName)
	if err != nil {
		return nil, err
	}
	meter := &Meter{
		interfaceName: interfaceName,
		counters:      counters,
		readAt:        time.Now(),
	}
	return meter, nil
}

func (meter *Meter) InterfaceName() string {
	return meter.interfaceName
}

// Read returns the throughput since the previous reading. The first call returns the throughput since
// NewMeter.
func (meter *Meter) Read() (Throughput, error) {
	counters, err := ReadCounters(meter.interfaceName)
	if err != nil {
		return UnknownThroughput(), err
	}
	now := time.Now()
	throughput := ThroughputBetween(meter.counters, counters, now.Sub(meter.readAt))
	meter.counters = counters
	meter.readAt = now
	return throughput, nil
}
