// Package company connects this computer to the server of a company. The computer sends all requests. The
// server can respond only with the names of known repairs and with tasks for Claude Code or Codex (see package
// agents).
package company

import "deriba/internal/repair"

// Computer describes this computer in the dashboard.
type Computer struct {
	Name          string `json:"name"`
	Person        string `json:"person"`
	Model         string `json:"model"`
	OSVersion     string `json:"os_version"`
	DeribaVersion string `json:"deriba_version"`
	// IsServer is an estimate that an administrator can correct.
	IsServer   bool `json:"is_server"`
	IsPortable bool `json:"is_portable"`
	IsVirtual  bool `json:"is_virtual"`
}

// Report is the body of a request to the server.
type Report struct {
	Computer Computer        `json:"computer"`
	Problem  *PresentProblem `json:"problem"`
	Problems []PastProblem   `json:"problems"`
	Repairs  []PastRepair    `json:"repairs"`
	Minutes  []Minute        `json:"minutes"`
	Results  []Result        `json:"results"`
	// Sign is "stop" in the last report before the recorder stops, and otherwise empty.
	Sign string `json:"sign"`
}

// PresentProblem is the current problem.
type PresentProblem struct {
	Cause string `json:"cause"`
	// Repair is the repair that the company can start remotely, or empty.
	Repair repair.ID `json:"repair"`
}

type PastProblem struct {
	Key                string `json:"key"`
	Cause              string `json:"cause"`
	StartedUnixSeconds int64  `json:"started_unix_seconds"`
	EndedUnixSeconds   int64  `json:"ended_unix_seconds"`
	// IsPrivate is true if the problem did not occur in an office. The start is then replaced by noon of that
	// day.
	IsPrivate bool `json:"is_private"`
}

// PastRepair is a completed repair.
type PastRepair struct {
	Record string        `json:"record"`
	Repair repair.ID     `json:"repair"`
	Origin repair.Origin `json:"origin"`
	State  repair.State  `json:"state"`
	// Reason tells the server, for example, whether a repair that was undone had solved the problem.
	Reason        repair.Reason `json:"reason,omitempty"`
	AtUnixSeconds int64         `json:"at_unix_seconds"`
	Seconds       int64         `json:"seconds"`
	// IsPrivate is true if the repair was not made in an office. The time is then replaced by noon of that day.
	IsPrivate bool `json:"is_private"`
}

// Minute contains the results of one target in one minute. The field Minute is the number of minutes since
// 1970.
type Minute struct {
	Target       string   `json:"target"`
	Minute       int64    `json:"minute"`
	LostPercent  float64  `json:"lost_percent"`
	Milliseconds *float64 `json:"milliseconds"`
}

// Result is the outcome of a command.
type Result struct {
	Command string `json:"command"`
	// State is a repair.State or "refused".
	State  string `json:"state"`
	Reason string `json:"reason"`
	Record string `json:"record"`
}

// StateRefused is the state of a command that this computer did not execute.
const StateRefused = "refused"

// Command is a request from the dashboard.
type Command struct {
	ID string `json:"id"`
	// Kind is KindRepair or KindUndo.
	Kind   string    `json:"kind"`
	Repair repair.ID `json:"repair"`
	Record string    `json:"record"`
}

const (
	KindRepair = "repair"
	KindUndo   = "undo"
)

// Reply is the response of the server to a Report.
type Reply struct {
	Company string `json:"company"`
	// Service is the assistant.Service that answers questions for the company. It is empty if the company has
	// not added an API key.
	Service            string    `json:"service"`
	NextContactSeconds int64     `json:"next_contact_seconds"`
	WantsDetails       bool      `json:"wants_details"`
	Commands           []Command `json:"commands"`
	repair.ServerRules
}
