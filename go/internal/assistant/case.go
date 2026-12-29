package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"deriba/internal/repair"
)

// Case is the context that a language model receives. It does not contain notes. The names and addresses of
// the network are replaced with placeholders before the case is sent (see Names).
type Case struct {
	// Text is the message of the user, or the automatic question of Deriba.
	Text string `json:"text"`
	// Previous is the previous question and its answer, or nil if there was none in the last minutes.
	Previous *Exchange `json:"previous,omitempty"`
	// Now is in local time.
	Now     string `json:"now"`
	Weekday string `json:"weekday"`
	// Card is the problem that the user currently sees.
	Card       CardCase       `json:"card"`
	Connection ConnectionCase `json:"connection"`
	// Problems contains the outages of the last days, latest first. It is nil if the measurements are not
	// available.
	Problems []Problem `json:"problems"`
	// PossibleRepairs contains the repairs that fit the current situation and that the rules allow.
	PossibleRepairs []PossibleRepair `json:"possible_repairs"`
	// Repairs contains the repairs of the last days, latest first.
	Repairs []PastRepair `json:"repairs"`
	// CanUndo is true if the latest repair can be undone.
	CanUndo bool `json:"can_undo"`
	// Rules contains the permissions of the user as sentences.
	Rules []string `json:"rules"`
}

// Exchange is an earlier question and its answer.
type Exchange struct {
	Text   string    `json:"text"`
	Answer string    `json:"answer"`
	Action Action    `json:"action"`
	Repair repair.ID `json:"repair,omitempty"`
}

type CardCase struct {
	Headline string `json:"headline"`
	// Advice says what the user can do if Deriba cannot repair the problem.
	Advice  string   `json:"advice"`
	Reasons []string `json:"reasons"`
}

type ConnectionCase struct {
	IsWiFi          bool `json:"is_wifi"`
	VPNIsConnected  bool `json:"vpn_is_connected"`
	RouterAnswers   bool `json:"router_answers"`
	InternetAnswers bool `json:"internet_answers"`
	// InternetAnswersPastVPN is true if the internet responds to connections that bypass the VPN.
	InternetAnswersPastVPN bool `json:"internet_answers_past_vpn"`
	NamesAreFound          bool `json:"names_are_found"`
	NeedsSignIn            bool `json:"needs_sign_in"`
}

// Problem is a period in which the internet connection did not work normally.
type Problem struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Kind    string `json:"kind"`
	Summary string `json:"summary"`
}

// PossibleRepair is a repair that the model can choose.
type PossibleRepair struct {
	Repair repair.ID `json:"repair"`
	// Does is the label of the button, and Risk describes the side effects.
	Does string `json:"does"`
	Risk string `json:"risk"`
}

// PastRepair is an entry of the repair log.
type PastRepair struct {
	At   string `json:"at"`
	Text string `json:"text"`
}

// LocalTime formats a time in the format of the case.
func LocalTime(moment time.Time) string { return moment.Local().Format(timeLayout) }

// Tool is a measurement that the model can request. Tools must not change anything.
type Tool struct {
	Name        string
	Description string
	// Fields are the required text parameters.
	Fields []Field
	// Run returns the result as text for the model.
	Run func(ctx context.Context, fields map[string]string) (string, error)
}

type Field struct{ Name, Description string }

// parameters returns the properties and the required fields of the JSON schema.
func (tool Tool) parameters() (properties map[string]any, required []string) {
	properties, required = map[string]any{}, []string{}
	for _, field := range tool.Fields {
		properties[field.Name] = map[string]any{"type": "string", "description": field.Description}
		required = append(required, field.Name)
	}
	return properties, required
}

type Request struct {
	Case  Case
	Tools []Tool
	Names *Names
	Now   time.Time
	// IsAutomatic is true if Deriba asks without a message of the user.
	IsAutomatic bool
}

// document returns the case as JSON and replaces names and addresses with placeholders.
func (request Request) document() (string, error) {
	covered := request.Case
	covered.Text = request.Names.Cover(covered.Text)
	if previous := request.Case.Previous; previous != nil {
		covered.Previous = &Exchange{
			Text: request.Names.Cover(previous.Text), Answer: request.Names.Cover(previous.Answer), Action: previous.Action, Repair: previous.Repair,
		}
	}
	covered.Card = CardCase{
		Headline: request.Names.Cover(covered.Card.Headline), Advice: request.Names.Cover(covered.Card.Advice), Reasons: request.coverAll(covered.Card.Reasons),
	}
	covered.Rules = request.coverAll(covered.Rules)
	covered.Problems = slices.Clone(covered.Problems)
	for index := range covered.Problems {
		covered.Problems[index].Summary = request.Names.Cover(covered.Problems[index].Summary)
	}
	covered.Repairs = slices.Clone(covered.Repairs)
	for index := range covered.Repairs {
		covered.Repairs[index].Text = request.Names.Cover(covered.Repairs[index].Text)
	}
	content, err := json.Marshal(covered)
	return string(content), err
}

func (request Request) coverAll(texts []string) []string {
	covered := make([]string, 0, len(texts))
	for _, text := range texts {
		covered = append(covered, request.Names.Cover(text))
	}
	return covered
}
