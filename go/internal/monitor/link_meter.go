package monitor

import (
	"time"

	"deriba/internal/link"
	"deriba/internal/minute"
	"deriba/internal/pinglog"
)

// linkMeter measures the traffic and the Wi-Fi connection in each minute.
type linkMeter struct {
	readCounters    func(interfaceName string) (link.Counters, error)
	minuteStartedAt time.Time
	// interfaceName is empty while the link is unknown.
	interfaceName        string
	tunnelInterfaceNames []string
	// wifi is the latest reading in this minute, or nil.
	wifi *link.WiFi
	// count is nil until the counters of the interface have been read.
	count *trafficCount
}

// trafficCount is the traffic of an interface in the current minute. startedAt and readAt contain a monotonic
// clock reading, so their difference does not include sleep.
type trafficCount struct {
	startedAt time.Time
	readAt    time.Time
	// counters is the reading at readAt, and traffic is the sum up to that time.
	counters link.Counters
	traffic  link.Traffic
}

func newLinkMeter(readCounters func(interfaceName string) (link.Counters, error), now time.Time) *linkMeter {
	return &linkMeter{readCounters: readCounters, minuteStartedAt: now.Truncate(minute.Length())}
}

// changeLink switches to another interface, or to other tunnels over the same interface. If the interface
// changes, the traffic of the current minute is counted again from zero.
func (meter *linkMeter) changeLink(interfaceName string, tunnelInterfaceNames []string, now time.Time) {
	meter.tunnelInterfaceNames = tunnelInterfaceNames
	if interfaceName == meter.interfaceName {
		return
	}
	meter.interfaceName = interfaceName
	meter.count = nil
	meter.countTraffic(now)
}

// read adds the traffic since the previous call. The first call after the end of a minute returns the result
// of that minute. Other calls return nil.
//
// It must be called every few seconds, because the byte counters of macOS restart at zero after 4 GiB (see
// link.TrafficBetween).
func (meter *linkMeter) read(now time.Time) *pinglog.LinkReading {
	meter.countTraffic(now)
	minuteStartedAt := now.Truncate(minute.Length())
	if minuteStartedAt.Equal(meter.minuteStartedAt) {
		return nil
	}
	finished := &pinglog.LinkReading{
		MinuteStartedAt: meter.minuteStartedAt,
		Sample: link.Sample{
			InterfaceName:        meter.interfaceName,
			TunnelInterfaceNames: meter.tunnelInterfaceNames,
			Throughput:           meter.throughput(),
			WiFi:                 meter.wifi,
		},
	}
	meter.minuteStartedAt = minuteStartedAt
	meter.wifi = nil
	if meter.count != nil {
		meter.count.startedAt = meter.count.readAt
		meter.count.traffic = link.Traffic{}
	}
	return finished
}

func (meter *linkMeter) throughput() link.Throughput {
	if meter.count == nil {
		return link.UnknownThroughput()
	}
	return meter.count.traffic.Throughput(meter.count.readAt.Sub(meter.count.startedAt))
}

func (meter *linkMeter) countTraffic(now time.Time) {
	if meter.interfaceName == "" {
		return
	}
	counters, err := meter.readCounters(meter.interfaceName)
	if err != nil {
		// The next reading will include these bytes. `deriba link` reports the error.
		return
	}
	if meter.count == nil {
		meter.count = &trafficCount{startedAt: now, readAt: now, counters: counters}
		return
	}
	meter.count.traffic = meter.count.traffic.Plus(link.TrafficBetween(meter.count.counters, counters))
	meter.count.counters = counters
	meter.count.readAt = now
}
