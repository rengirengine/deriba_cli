package config

import (
	"fmt"
	"os"
	"strings"

	"deriba/internal/alertpattern"
)

// Position is the place where a value is written. It is zero for defaults.
type Position struct {
	File string `json:"file"`
	Line int    `json:"line"`
}

func (position Position) String() string {
	return fmt.Sprintf("%s:%d", position.File, position.Line)
}

type OriginKind string

const (
	OriginKindSetHere   OriginKind = "set_here"  // set in the section itself
	OriginKindInherited OriginKind = "inherited" // set in a parent section
	OriginKindTarget    OriginKind = "target"    // a probe setting that the target sets (used only in an Explanation)
	OriginKindDefault   OriginKind = "default"
)

// ResolvedValue is an effective value and its origin.
type ResolvedValue struct {
	Value         string
	origin        OriginKind
	position      Position // zero for defaults
	inheritedFrom string   // the section that sets an inherited value ("*** Targets ***" for the root)
	defaultReason string
}

func setHere(variable rawVariable) ResolvedValue {
	return ResolvedValue{
		Value:    variable.value,
		origin:   OriginKindSetHere,
		position: variable.position,
	}
}

func defaultValue(value string, reason string) ResolvedValue {
	return ResolvedValue{
		Value:         value,
		origin:        OriginKindDefault,
		defaultReason: reason,
	}
}

// asInheritedFrom returns the value as subsections of sectionName inherit it. An inherited value keeps its
// original section.
func (value ResolvedValue) asInheritedFrom(sectionName string) ResolvedValue {
	if value.origin == OriginKindSetHere {
		value.origin = OriginKindInherited
		value.inheritedFrom = sectionName
	}
	return value
}

type Diagnostic struct {
	Position Position
	Message  string
}

func newDiagnostic(position Position, format string, arguments ...any) Diagnostic {
	return Diagnostic{Position: position, Message: fmt.Sprintf(format, arguments...)}
}

func (diagnostic Diagnostic) String() string {
	if diagnostic.Position.File == "" {
		return diagnostic.Message
	}
	return diagnostic.Position.String() + ": " + diagnostic.Message
}

func (diagnostic Diagnostic) WarningString() string {
	return "warning: " + diagnostic.String()
}

type Error struct {
	Errors []Diagnostic
	// Warnings accompany the errors, because a typo that causes an error is often reported only as a warning. It
	// is empty for syntax errors.
	Warnings []Diagnostic
}

func (configurationError *Error) Error() string {
	var lines []string
	for _, diagnostic := range configurationError.Errors {
		lines = append(lines, diagnostic.String())
	}
	for _, warning := range configurationError.Warnings {
		lines = append(lines, warning.WarningString())
	}
	return strings.Join(lines, "\n")
}

type General struct {
	DataDirectory   string // datadir, or LoadOptions.DefaultDataDirectory
	SendmailProgram string
}

// ProbeInstance is a probe section without subprobes, a subprobe, or a probe type that a target uses without
// a section in *** Probes ***.
type ProbeInstance struct {
	Type     string                   // the type in Deriba, such as ICMP for FPing
	Settings map[string]ResolvedValue // the settings written in the probe section

	name       string                   // the name written in `probe = ...`
	variables  map[string]ResolvedValue // paceVariables, step and pings of the probe section
	position   Position
	isImplicit bool // used without a section in *** Probes ***
	step       smokePingStep
}

type AlertDefinition struct {
	Name       string
	Type       alertpattern.Kind
	Pattern    *alertpattern.Pattern
	Comment    string
	Recipients string // as written, from the alert or else from *** Alerts ***
	// RecipientList contains the parsed Recipients.
	RecipientList []Recipient
	EdgeTrigger   bool
}

type Alerts struct {
	Sender      string
	Definitions map[string]*AlertDefinition
	Order       []string
}

type TargetSection struct {
	Name       string // empty for the root
	Identifier string // such as "Internet.Cloudflare", empty for the root
	Host       string
	ProbeName  string
	Title      string
	AlertNames []string
	// AdditionalRecipients are the recipients in the alertee variable. They are notified in addition to the
	// recipients of the alerts.
	AdditionalRecipients []Recipient
	// Pace is set only for measured targets.
	Pace Pace

	parent   *TargetSection
	position Position
	// own contains the variables written in this section. effective adds the inherited values and the defaults.
	own              map[string]ResolvedValue
	effective        map[string]ResolvedValue
	multihostMembers []string // identifiers of the listed targets if host is such a list
}

// IsMeasured returns false for groups and for multihost targets, whose host is a list of target paths. It
// must not use multihostMembers, which may not be resolved yet.
func (target *TargetSection) IsMeasured() bool {
	return target.Host != "" && !strings.HasPrefix(target.Host, "/")
}

type Configuration struct {
	General    General
	Probes     map[string]*ProbeInstance
	Alerts     Alerts
	Warnings   []Diagnostic
	allTargets []*TargetSection // depth-first, without the root
}

type LoadOptions struct {
	// DefaultDataDirectory applies if *** General *** does not set datadir.
	DefaultDataDirectory string
	// Strict turns warnings about unknown variables into errors.
	Strict bool
	// ReadFile defaults to os.ReadFile. It also reads @include files.
	ReadFile func(path string) ([]byte, error)
}

func (options LoadOptions) withDefaults() LoadOptions {
	if options.ReadFile == nil {
		options.ReadFile = os.ReadFile
	}
	return options
}
