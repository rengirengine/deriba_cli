package record

// This file stores the state of a Builder as JSON. Each file of the ping log begins with this state, so that
// its records can be calculated without the previous files.

import (
	"encoding/json"
	"fmt"
	"time"

	"deriba/internal/sampler"
)

// StateVersion must change when the JSON form changes or when the same observations result in different
// records. Otherwise, a recorder that continues after an update could omit or duplicate records.
const StateVersion = 2

type builderState struct {
	Targets          []*target            `json:"targets"`
	Waiting          []waitingObservation `json:"waiting"`
	Now              time.Time            `json:"now"`
	Minutes          []*openMinute        `json:"minutes"`
	Pause            *Pause               `json:"pause"`
	Network          sampler.Network      `json:"network"`
	KnowsNetwork     bool                 `json:"knows_network"`
	ConnectedNetwork sampler.Network      `json:"connected_network"`
}

// MarshalJSON omits the finished records, so Take must be called first.
func (builder *Builder) MarshalJSON() ([]byte, error) {
	return json.Marshal(builderState{
		Targets:          builder.targets,
		Waiting:          builder.waiting,
		Now:              builder.now,
		Minutes:          builder.minutes,
		Pause:            builder.pause,
		Network:          builder.network,
		KnowsNetwork:     builder.knowsNetwork,
		ConnectedNetwork: builder.connectedNetwork,
	})
}

// UnmarshalJSON replaces the builder with the stored one.
func (builder *Builder) UnmarshalJSON(text []byte) error {
	var state builderState
	err := json.Unmarshal(text, &state)
	if err != nil {
		return fmt.Errorf("the recorder cannot read the state of its calculations: %w", err)
	}
	*builder = Builder{
		targets:          state.Targets,
		waiting:          state.Waiting,
		now:              state.Now,
		minutes:          state.Minutes,
		pause:            state.Pause,
		network:          state.Network,
		knowsNetwork:     state.KnowsNetwork,
		connectedNetwork: state.ConnectedNetwork,
	}
	for _, target := range builder.targets {
		target.builder = builder
	}
	return nil
}
