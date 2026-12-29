package replay

import (
	"errors"
	"time"

	"deriba/internal/link"
	"deriba/internal/pinglog"
	"deriba/internal/recorder"
	"deriba/internal/sampler"
)

// Record simulates the periods and records the measurements of the laptop in the data directory of the
// options. It returns the outages during which the laptop was connected to the network. The recorder restarts
// occasionally. The seed determines all random events of the simulation.
func Record(options recorder.Options, periods []Period, start time.Time, seed uint64) ([]Outage, error) {
	computer := newComputer(newPlan(), start, seed)
	laptop := &laptopRecorder{options: options, computer: computer}
	computer.start = laptop.start
	computer.receive = laptop.receive
	computer.play(periods)
	laptop.write()
	laptop.close()
	return computer.network.outagesWhileConnected(), errors.Join(laptop.problems...)
}

// laptopRecorder passes the observations of a computer to a recorder.
type laptopRecorder struct {
	options    recorder.Options
	computer   *computer
	recorder   *recorder.Recorder
	startCount int
	// batch contains the observations of about one second.
	batch     pinglog.Batch
	writtenAt time.Time
	seenAt    time.Time
	problems  []error
}

func (laptop *laptopRecorder) addProblem(err error) {
	if err != nil {
		laptop.problems = append(laptop.problems, err)
	}
}

// start begins to measure again. Every second call simulates a new configuration, and the recorder continues.
// The other calls simulate a restart of the whole program.
func (laptop *laptopRecorder) start(at time.Time) {
	laptop.write()
	if laptop.startCount%2 == 0 {
		laptop.close()
		opened, err := recorder.Open(laptop.options, at)
		laptop.addProblem(err)
		laptop.recorder = opened
	}
	laptop.startCount++
	if laptop.recorder != nil {
		laptop.addProblem(laptop.recorder.Start(targetDocuments(), at))
	}
}

func (laptop *laptopRecorder) close() {
	if laptop.recorder != nil {
		laptop.addProblem(laptop.recorder.Close())
		laptop.recorder = nil
	}
}

// receive writes the collected observations once per second.
func (laptop *laptopRecorder) receive(observations []sampler.Observation, completeUntil time.Time) {
	now := laptop.computer.now.Wall
	laptop.readLink(now)
	laptop.batch.Observations = append(laptop.batch.Observations, observations...)
	laptop.batch.CompleteUntil = completeUntil
	if now.Sub(laptop.writtenAt) >= time.Second {
		laptop.write()
	}
}

func (laptop *laptopRecorder) write() {
	if laptop.recorder == nil || laptop.batch.CompleteUntil.IsZero() {
		return
	}
	laptop.batch.Networks = networkDocuments
	now := laptop.computer.now.Wall
	laptop.addProblem(laptop.recorder.Receive(laptop.batch, now))
	laptop.batch = pinglog.Batch{}
	laptop.writtenAt = now
}

// networkDocuments describes the home network and the state without a network.
var networkDocuments = map[sampler.Network]pinglog.NetworkDocument{
	homeNetwork:       describeHomeNetwork(),
	sampler.Network{}: pinglog.DescribeNetwork(sampler.Network{}),
}

func describeHomeNetwork() pinglog.NetworkDocument {
	interfaceName := wifiInterface
	isWiFi := true
	document := pinglog.DescribeNetwork(homeNetwork)
	document.InterfaceName = &interfaceName
	document.IsWiFi = &isWiFi
	document.GatewayAddresses = []string{routerAddress}
	return document
}

// readLink adds simulated link data at the end of a minute. Minutes that were interrupted by a sleep are
// skipped, because their counters would be useless.
func (laptop *laptopRecorder) readLink(now time.Time) {
	minuteStartedAt := laptop.seenAt.Truncate(time.Minute)
	minuteEndedAt := minuteStartedAt.Add(time.Minute)
	laptop.seenAt = now
	if now.Before(minuteEndedAt) || now.Sub(minuteEndedAt) > 10*time.Second {
		return
	}
	random := laptop.computer.random
	receivedBitsPerSecond := 50e3 + 500e3*random.Float64()
	if random.IntN(20) == 0 {
		receivedBitsPerSecond = 40e6 + 20e6*random.Float64()
	}
	reading := pinglog.LinkReading{
		MinuteStartedAt: minuteStartedAt,
		Sample: link.Sample{
			InterfaceName: wifiInterface,
			Throughput: link.Throughput{
				ReceivedBitsPerSecond: receivedBitsPerSecond,
				SentBitsPerSecond:     receivedBitsPerSecond / 10,
			},
			WiFi: &link.WiFi{
				Channel:                       36,
				BandGigahertz:                 5,
				ChannelWidthMegahertz:         80,
				SignalDBm:                     float64(-70 + random.IntN(20)),
				NoiseDBm:                      -92,
				TransmitRateMegabitsPerSecond: 866,
				PHYMode:                       "802.11ac",
			},
		},
	}
	laptop.batch.LinkReadings = append(laptop.batch.LinkReadings, reading)
}
