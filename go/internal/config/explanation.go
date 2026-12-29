package config

// This file collects the data of `deriba config explain`. Explain formats it as text, and --json prints it
// unchanged.

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"deriba/internal/alertpattern"
	"deriba/internal/history"
	"deriba/internal/probe"
)

type Explanation struct {
	TargetIdentifier string `json:"target_identifier"`
	// IsMeasured is false for groups and multihost targets.
	IsMeasured bool               `json:"is_measured"`
	Position   Position           `json:"position"`
	Settings   []ExplainedSetting `json:"settings"`
	// MemberTargetIdentifiers is empty except for multihost targets.
	MemberTargetIdentifiers []string `json:"member_target_identifiers"`
	// Probe and Storage are nil and Alerts is empty if the target is not measured.
	Probe   *ExplainedProbe   `json:"probe"`
	Storage *ExplainedStorage `json:"storage"`
	Alerts  []ExplainedAlert  `json:"alerts"`
}

type ExplainedSetting struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Unit is a word such as "seconds". It is empty for values without a unit and for all settings of the target
	// section.
	Unit   string          `json:"unit"`
	Origin ExplainedOrigin `json:"origin"`
}

type ExplainedOrigin struct {
	Kind OriginKind `json:"kind"`
	// Section is the section from which the value is inherited, such as "Internet" or "*** Targets ***", or nil.
	Section *string `json:"section"`
	// Position is nil unless Kind is set_here or inherited.
	Position *Position `json:"position"`
	// Description states the origin in words, without the position.
	Description string `json:"description"`
	// textWithPosition is Description including the position, for the text output.
	textWithPosition string
}

// ExplainedProbe describes the probe of a target. Settings begins with the variables that determine the
// interval.
type ExplainedProbe struct {
	ProbeName string `json:"probe_name"`
	ProbeType string `json:"probe_type"`
	// Position is nil for a probe without a section in *** Probes ***.
	Position *Position          `json:"position"`
	Settings []ExplainedSetting `json:"settings"`
}

type ExplainedStorage struct {
	DataFilePath string `json:"data_file_path"`
	// HopDirectory is nil for probes that do not measure hops.
	HopDirectory *string    `json:"hop_directory"`
	KeptData     []KeptData `json:"kept_data"`
}

// KeptData describes how long the recorder keeps one kind of measurement.
type KeptData struct {
	// ResolutionSeconds is the time that a row covers, or nil for single pings.
	ResolutionSeconds *int64 `json:"resolution_seconds"`
	KeptSeconds       int64  `json:"kept_seconds"`
	Description       string `json:"description"`
}

type ExplainedAlert struct {
	AlertName          string            `json:"alert_name"`
	AlertType          alertpattern.Kind `json:"alert_type"`
	Pattern            string            `json:"pattern"`
	PatternExplanation string            `json:"pattern_explanation"`
}

func (configuration *Configuration) Explanation(target *TargetSection) Explanation {
	explanation := Explanation{
		TargetIdentifier:        target.Identifier,
		IsMeasured:              target.IsMeasured(),
		Position:                target.position,
		Settings:                explainTargetSettings(target),
		MemberTargetIdentifiers: append([]string{}, target.multihostMembers...),
		Alerts:                  []ExplainedAlert{},
	}
	if !explanation.IsMeasured {
		return explanation
	}
	// Parse rejects a measured target whose probe does not exist.
	instance := configuration.Probes[target.ProbeName]
	explanation.Probe = explainProbe(target, instance)
	explanation.Storage = configuration.explainStorage(target, instance)
	for _, alertName := range target.AlertNames {
		definition := configuration.Alerts.Definitions[alertName]
		explainedAlert := ExplainedAlert{
			AlertName:          alertName,
			AlertType:          definition.Type,
			Pattern:            definition.Pattern.Source,
			PatternExplanation: definition.Pattern.Explain(),
		}
		explanation.Alerts = append(explanation.Alerts, explainedAlert)
	}
	return explanation
}

// explanationLeadingNames are listed first and in this order. The other settings are sorted by name.
var explanationLeadingNames = []string{"host", "probe", "title", "alerts"}

func explainTargetSettings(target *TargetSection) []ExplainedSetting {
	settings := []ExplainedSetting{}
	for name, value := range target.effective {
		setting := ExplainedSetting{
			Name:   name,
			Value:  value.Value,
			Origin: explainOrigin(value, "target section"),
		}
		// Unlike the effective value, AlertNames does not contain duplicates.
		if name == "alerts" {
			setting.Value = strings.Join(target.AlertNames, ", ")
		}
		settings = append(settings, setting)
	}
	slices.SortFunc(settings, compareTargetSettings)
	return settings
}

func compareTargetSettings(setting ExplainedSetting, otherSetting ExplainedSetting) int {
	rank := slices.Index(explanationLeadingNames, setting.Name)
	otherRank := slices.Index(explanationLeadingNames, otherSetting.Name)
	isLeading := rank >= 0
	otherIsLeading := otherRank >= 0
	switch {
	case isLeading && otherIsLeading:
		return rank - otherRank
	case isLeading:
		return -1
	case otherIsLeading:
		return 1
	}
	return strings.Compare(setting.Name, otherSetting.Name)
}

// explainOrigin describes the origin of a value. The kind of its section is "target section" or "probe section".
func explainOrigin(value ResolvedValue, sectionKind string) ExplainedOrigin {
	if value.origin == OriginKindDefault {
		return originWithoutPosition(OriginKindDefault, "default: "+value.defaultReason)
	}
	origin := ExplainedOrigin{
		Kind:        value.origin,
		Position:    &value.position,
		Description: "set in the " + sectionKind,
	}
	if value.origin == OriginKindInherited {
		origin.Section = &value.inheritedFrom
		origin.Description = "inherited from the section " + value.inheritedFrom
	}
	origin.textWithPosition = fmt.Sprintf("%s (%v)", origin.Description, value.position)
	return origin
}

// originWithoutPosition is used for defaults and for probe settings that the target sets.
func originWithoutPosition(kind OriginKind, description string) ExplainedOrigin {
	return ExplainedOrigin{
		Kind:             kind,
		Description:      description,
		textWithPosition: description,
	}
}

func explainProbe(target *TargetSection, instance *ProbeInstance) *ExplainedProbe {
	explainedProbe := &ExplainedProbe{
		ProbeName: instance.name,
		ProbeType: instance.Type,
		Settings:  explainPace(target, instance),
	}
	if !instance.isImplicit {
		explainedProbe.Position = &instance.position
	}
	for _, setting := range probe.DescribeKnownType(instance.Type).Settings {
		explainedProbe.Settings = append(explainedProbe.Settings, explainProbeSetting(target, instance, setting))
	}
	return explainedProbe
}

func explainPace(target *TargetSection, instance *ProbeInstance) []ExplainedSetting {
	var explainedSettings []ExplainedSetting
	for _, setting := range PaceSettings(instance.Type) {
		value := target.Pace.variables[setting.Name]
		explainedSetting := ExplainedSetting{
			Name:   setting.Name,
			Value:  value.Value,
			Unit:   setting.Unit,
			Origin: explainOrigin(value, "probe section"),
		}
		_, isSetForTarget := target.effective[setting.Name]
		if isSetForTarget {
			explainedSetting.Origin = originWithoutPosition(OriginKindTarget, "set for the target")
		}
		explainedSettings = append(explainedSettings, explainedSetting)
	}
	return explainedSettings
}

// explainProbeSetting looks up a probe setting in this order: the target (if the setting is allowed there),
// the probe section, the default of the probe type.
func explainProbeSetting(target *TargetSection, instance *ProbeInstance, setting probe.SettingDescription) ExplainedSetting {
	explainedSetting := ExplainedSetting{
		Name:   setting.Name,
		Value:  setting.DefaultValue,
		Unit:   setting.Unit,
		Origin: originWithoutPosition(OriginKindDefault, "default of "+instance.Type+" probes"),
	}
	targetValue, isSetForTarget := target.effective[setting.Name]
	probeValue, isSetForProbe := instance.Settings[setting.Name]
	switch {
	case isSetForTarget && setting.SettableOnTarget:
		explainedSetting.Value = targetValue.Value
		explainedSetting.Origin = originWithoutPosition(OriginKindTarget, "set for the target")
	case isSetForProbe:
		explainedSetting.Value = probeValue.Value
		explainedSetting.Origin = explainOrigin(probeValue, "probe section")
	}
	return explainedSetting
}

func (configuration *Configuration) explainStorage(target *TargetSection, instance *ProbeInstance) *ExplainedStorage {
	store := history.NewStore(configuration.General.DataDirectory, nil)
	storage := &ExplainedStorage{
		DataFilePath: store.TargetPath(target.Identifier),
		KeptData:     keptDataOfTargets(),
	}
	if probe.DescribeKnownType(instance.Type).MeasuresHops {
		hopDirectory := filepath.Dir(store.RouterPath(target.Identifier, 1))
		storage.HopDirectory = &hopDirectory
	}
	return storage
}

// keptDataOfTargets must agree with the retention times in the packages pinglog and history.
func keptDataOfTargets() []KeptData {
	const secondsPerDay = 24 * 60 * 60
	minuteSeconds := int64(60)
	hourSeconds := 60 * minuteSeconds
	return []KeptData{
		{
			KeptSeconds: 7 * secondsPerDay,
			Description: "individual pings for 7 days",
		},
		{
			ResolutionSeconds: &minuteSeconds,
			KeptSeconds:       90 * secondsPerDay,
			Description:       "statistics per minute for 90 days",
		},
		{
			ResolutionSeconds: &hourSeconds,
			KeptSeconds:       5 * 365 * secondsPerDay,
			Description:       "statistics per hour for 5 years",
		},
	}
}
