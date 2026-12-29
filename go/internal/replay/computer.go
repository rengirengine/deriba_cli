package replay

import (
	"container/heap"
	"math/rand/v2"
	"time"

	"deriba/internal/sampler"
)

// meanTimeBetweenRestarts is the average time awake after which the sampler restarts, for example because of
// a new configuration.
const meanTimeBetweenRestarts = 4 * time.Hour

// computer simulates a laptop with a sampler. Its clock advances only during the simulation. Therefore, a
// week takes seconds.
type computer struct {
	// receive is called with the observations of the sampler.
	receive func(observations []sampler.Observation, completeUntil time.Time)
	// start is called when a new sampler starts.
	start func(at time.Time)
	// wakeCount is the number of times that the sampler had to run while the computer used battery power.
	// awakeOnBattery is the duration of this time.
	wakeCount      int
	awakeOnBattery time.Duration
	// receiveFate is called with the actual fate of each requested ping. It can be nil.
	receiveFate func(fate fate)

	plan    sampler.Plan
	random  *rand.Rand
	network network
	sampler *sampler.Sampler
	now     sampler.Reading
	events  eventQueue
	// nextWorkAt is the time awake at which the sampler must run again.
	nextWorkAt time.Duration
	restartAt  time.Duration
}

// fate is the simulated result of a ping.
type fate struct {
	targetIdentifier string
	hopNumber        int
	sentAt           time.Time
	// hasLeft is false if the ping could not be sent because the Wi-Fi was not connected.
	hasLeft bool
	// answerDelay is the time until the response arrives, or 0 if the ping does not get a response.
	answerDelay time.Duration
}

// newComputer returns a laptop that starts to measure the plan at start. The seed determines all random
// events of the simulation.
func newComputer(plan sampler.Plan, start time.Time, seed uint64) *computer {
	random := rand.New(rand.NewPCG(seed, 0))
	return &computer{
		plan:    plan,
		random:  random,
		network: newNetwork(random),
		now:     sampler.Reading{Wall: start},
	}
}

// span is a period with its start and end on the simulated clock.
type span struct {
	startedAt   time.Time
	endedAt     time.Time
	isAwake     bool
	isOnBattery bool
}

func (span span) duration() time.Duration {
	return span.endedAt.Sub(span.startedAt)
}

// spansOf returns the span of each period. Periods last whole seconds. The spans in which the computer is
// awake are extended by up to half a second into the next span. Sleep can thus begin at any time between two
// pings, and a sleep of one second remains long enough to be detected.
func (computer *computer) spansOf(periods []Period) []span {
	var spans []span
	start := computer.now.Wall
	periodEnd := start
	for index, period := range periods {
		periodEnd = periodEnd.Add(period.Duration)
		end := periodEnd
		if period.IsAwake && index < len(periods)-1 {
			end = end.Add(computer.network.randomDuration(time.Second / 2))
		}
		spans = append(spans, span{
			startedAt:   start,
			endedAt:     end,
			isAwake:     period.IsAwake,
			isOnBattery: period.IsOnBattery,
		})
		start = end
	}
	return spans
}

// play simulates the periods and returns the outages of the network.
func (computer *computer) play(periods []Period) []Outage {
	spans := computer.spansOf(periods)
	computer.network.inventAbsences(spans)
	computer.network.inventOutages(spans)
	computer.plan.IsSaving = spans[0].isOnBattery
	computer.startSampler()
	for _, span := range spans {
		if span.isAwake {
			computer.stayAwake(span)
			continue
		}
		// Responses that are still in transit are lost during sleep.
		computer.events = nil
		computer.now.Wall = span.endedAt
	}
	computer.stopSampler()
	return computer.network.outages
}

// stayAwake runs the sampler until the end of the span.
func (computer *computer) stayAwake(span span) {
	if computer.plan.IsSaving != span.isOnBattery {
		computer.plan.IsSaving = span.isOnBattery
		computer.sampler.PowerChanged(span.isOnBattery, computer.now)
	}
	if span.isOnBattery {
		computer.awakeOnBattery += span.duration()
	}
	endAwake := computer.now.Awake + span.endedAt.Sub(computer.now.Wall)
	computer.work()
	for {
		next := computer.nextWorkAt + computer.lateness()
		if len(computer.events) > 0 {
			next = min(next, computer.events[0].at)
		}
		if next >= endAwake {
			computer.passTimeUntil(endAwake)
			return
		}
		computer.passTimeUntil(next)
		if computer.now.Awake >= computer.restartAt {
			computer.stopSampler()
			computer.startSampler()
		}
		computer.work()
	}
}

// longestLateness is the maximum delay of a timer.
const longestLateness = 3 * time.Second

// lateness returns the delay of a system timer. It is rarely longer than some milliseconds, but can reach
// seconds on a busy computer.
func (computer *computer) lateness() time.Duration {
	if computer.random.IntN(5000) == 0 {
		return computer.network.randomDuration(longestLateness)
	}
	return computer.network.randomDuration(2 * time.Millisecond)
}

func (computer *computer) passTimeUntil(awake time.Duration) {
	passed := max(awake-computer.now.Awake, 0)
	computer.now.Awake += passed
	computer.now.Wall = computer.now.Wall.Add(passed)
}

// startSampler starts a sampler with the addresses that the previous sampler resolved.
func (computer *computer) startSampler() {
	if computer.sampler != nil {
		known := computer.sampler.KnownAddresses()
		for index := range computer.plan.Targets {
			target := &computer.plan.Targets[index]
			target.KnownAddress = known[target.Identifier]
		}
	}
	computer.sampler = sampler.New(computer.plan, computer.now)
	untilRestart := computer.random.ExpFloat64() * float64(meanTimeBetweenRestarts)
	computer.restartAt = computer.now.Awake + time.Duration(untilRestart)
	computer.start(computer.now.Wall)
}

func (computer *computer) stopSampler() {
	computer.sampler.Stop(computer.now)
	computer.events = nil
	computer.report()
}

func (computer *computer) report() {
	computer.receive(computer.sampler.Take(), computer.sampler.CompleteUntil())
}

// work passes the events that are due to the sampler and executes the work that the sampler requests.
func (computer *computer) work() {
	if computer.plan.IsSaving {
		computer.wakeCount++
	}
	for len(computer.events) > 0 && computer.events[0].at <= computer.now.Awake {
		heap.Pop(&computer.events).(event).happen()
	}
	work := computer.sampler.Due(computer.now)
	if work.ChecksNetwork {
		computer.after(time.Millisecond, computer.checkNetwork)
	}
	for _, lookup := range work.Lookups {
		computer.lookUp(lookup)
	}
	for _, request := range work.Pings {
		computer.ping(request)
	}
	computer.nextWorkAt = work.NextAt
	computer.report()
}

func (computer *computer) checkNetwork() {
	if computer.network.isWiFiConnectedAt(computer.now.Wall) {
		computer.sampler.NetworkChecked(homeNetwork, computer.now)
		return
	}
	computer.sampler.NetworkChecked(sampler.Network{}, computer.now)
}

// lookUp simulates a DNS lookup. During an outage, the DNS server does not respond, and the lookup fails
// after the timeout of the resolver.
func (computer *computer) lookUp(lookup sampler.Lookup) {
	_, isOutage := outageAt(computer.network.outages, computer.now.Wall)
	isAnswered := !isOutage && computer.network.isWiFiConnectedAt(computer.now.Wall)
	delay := 20 * time.Millisecond
	if isOutage {
		delay = 5 * time.Second
	}
	computer.after(delay, func() {
		if isAnswered {
			computer.sampler.LookedUp(lookup, findTarget(lookup.TargetIdentifier).address, nil, computer.now)
			return
		}
		failure := sampler.Failure{Reason: sampler.ReasonNoAddress, Message: "the DNS server did not respond"}
		computer.sampler.LookedUp(lookup, "", &failure, computer.now)
	})
}

func (computer *computer) ping(request sampler.PingRequest) {
	fate := fate{
		targetIdentifier: request.TargetIdentifier,
		hopNumber:        request.HopNumber,
		sentAt:           computer.now.Wall,
		hasLeft:          computer.network.isWiFiConnectedAt(computer.now.Wall),
	}
	if fate.hasLeft {
		computer.sampler.Sent(request.Number, computer.now)
		fate.answerDelay = computer.receiveAnswer(request)
	} else {
		failure := sampler.Failure{Reason: sampler.ReasonNoRoute, Message: "no route to host"}
		computer.sampler.NotSent(request.Number, failure, computer.now)
	}
	if computer.receiveFate != nil {
		computer.receiveFate(fate)
	}
}

// receiveAnswer schedules the response to a ping and returns its delay. It returns 0 if the network loses the
// ping.
func (computer *computer) receiveAnswer(request sampler.PingRequest) time.Duration {
	reply := computer.network.replyTo(request, computer.now.Wall)
	if reply.isLost {
		return 0
	}
	answer := sampler.Answer{
		From:         reply.from,
		IsFromTarget: reply.isFromTarget,
		ReceivedAt:   computer.now.Awake + reply.delay,
	}
	arrive := func() {
		computer.sampler.Answered(request.Number, answer, computer.now)
	}
	computer.after(reply.delay, arrive)
	if reply.isDouble {
		computer.after(reply.delay+time.Millisecond, arrive)
	}
	return reply.delay
}

// event is a function that is called at a time awake.
type event struct {
	at     time.Duration
	happen func()
}

// after schedules a call of happen. The call is canceled if the computer sleeps or the sampler restarts
// before that time.
func (computer *computer) after(delay time.Duration, happen func()) {
	heap.Push(&computer.events, event{at: computer.now.Awake + delay, happen: happen})
}

// eventQueue is a heap (see container/heap) that is sorted by time.
type eventQueue []event

func (queue eventQueue) Len() int {
	return len(queue)
}

func (queue eventQueue) Less(first int, second int) bool {
	return queue[first].at < queue[second].at
}

func (queue eventQueue) Swap(first int, second int) {
	queue[first], queue[second] = queue[second], queue[first]
}

func (queue *eventQueue) Push(added any) {
	*queue = append(*queue, added.(event))
}

func (queue *eventQueue) Pop() any {
	last := len(*queue) - 1
	popped := (*queue)[last]
	*queue = (*queue)[:last]
	return popped
}
