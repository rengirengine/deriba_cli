package config

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"deriba/internal/probe"
	"deriba/internal/suggest"
	"deriba/internal/textfmt"
)

// MeasuredTargets returns the measured targets in the order of the configuration.
func (configuration *Configuration) MeasuredTargets() []*TargetSection {
	var measuredTargets []*TargetSection
	for _, target := range configuration.allTargets {
		if target.IsMeasured() {
			measuredTargets = append(measuredTargets, target)
		}
	}
	return measuredTargets
}

func (configuration *Configuration) TargetsOfProbe(probeName string) []*TargetSection {
	var targets []*TargetSection
	for _, target := range configuration.MeasuredTargets() {
		if target.ProbeName == probeName {
			targets = append(targets, target)
		}
	}
	return targets
}

func (instance *ProbeInstance) probeSettings() probe.Settings {
	settings := probe.Settings{}
	for name, value := range instance.Settings {
		settings[name] = value.Value
	}
	return settings
}

// FixedIPVersion returns 4 or 6 if the target is always measured over that IP version, otherwise 0 (see
// probe.FixedIPVersion).
func (configuration *Configuration) FixedIPVersion(target *TargetSection) int {
	instance := configuration.Probes[target.ProbeName]
	settings := instance.probeSettings()
	maps.Copy(settings, target.probeSettings(instance.Type))
	return probe.FixedIPVersion(instance.Type, settings, target.Host)
}

// probeSettings returns the effective settings of the target that this probe type allows in target sections.
func (target *TargetSection) probeSettings(probeType string) probe.Settings {
	settings := probe.Settings{}
	for _, name := range targetSettableProbeSettings(probeType) {
		value, isSet := target.effective[name]
		if isSet {
			settings[name] = value.Value
		}
	}
	return settings
}

// probedTargets returns the measured targets of a probe in the form that both the validation and the
// measurement use.
func (configuration *Configuration) probedTargets(instance *ProbeInstance) []probe.Target {
	var probedTargets []probe.Target
	for _, target := range configuration.TargetsOfProbe(instance.name) {
		probedTargets = append(probedTargets, probe.Target{
			Identifier: target.Identifier,
			Host:       target.Host,
			Settings:   target.probeSettings(instance.Type),
		})
	}
	return probedTargets
}

// ProbeNames returns the sorted names of all probes, including those without a section in *** Probes ***.
func (configuration *Configuration) ProbeNames() []string {
	return slices.Sorted(maps.Keys(configuration.Probes))
}

// FindTarget accepts an identifier ("Internet.Cloudflare"), a path ("/Internet/Cloudflare" or
// "Internet/Cloudflare") or an unambiguous name ("Cloudflare"). It ignores case if there is no exact match.
func (configuration *Configuration) FindTarget(query string) (*TargetSection, error) {
	identifier := strings.Trim(strings.ReplaceAll(strings.TrimSpace(query), "/", "."), ".")
	// The order matters, because the first matcher that finds a target determines the result.
	matchers := []targetMatcher{
		identifierMatchesExactly,
		identifierMatchesIgnoringCase,
		nameMatchesExactly,
		nameMatchesIgnoringCase,
	}
	for _, matches := range matchers {
		found := configuration.targetsMatching(matches, identifier)
		if len(found) == 1 {
			return found[0], nil
		}
		if len(found) > 1 {
			return nil, fmt.Errorf("more than one target has the name %q. Write the full name %s", query,
				textfmt.JoinWithConjunction(targetIdentifiers(found), "or"))
		}
	}
	suggestion := suggest.DidYouMean(identifier, configuration.targetSpellings())
	if suggestion != "" {
		return nil, fmt.Errorf("unknown target %q%s", query, suggestion)
	}
	return nil, fmt.Errorf("unknown target %q (%s)", query, configuration.DescribeMeasuredTargets())
}

// targetSpellings returns the identifiers and the unique names of all targets. FindTarget uses them to
// suggest a correction.
func (configuration *Configuration) targetSpellings() []string {
	targetsByName := map[string]int{}
	for _, target := range configuration.allTargets {
		targetsByName[target.Name]++
	}
	spellings := targetIdentifiers(configuration.allTargets)
	for _, target := range configuration.allTargets {
		if targetsByName[target.Name] == 1 {
			spellings = append(spellings, target.Name)
		}
	}
	return spellings
}

// DescribeMeasuredTargets returns a phrase such as "Deriba measures the targets Internet.Cloudflare and
// Internet.Google". For more than 12 targets, it refers to a command that lists them.
func (configuration *Configuration) DescribeMeasuredTargets() string {
	identifiers := targetIdentifiers(configuration.MeasuredTargets())
	switch {
	case len(identifiers) == 0:
		return "Deriba does not measure any targets, because the setting host is missing in *** Targets ***"
	case len(identifiers) == 1:
		return "Deriba measures only the target " + identifiers[0]
	case len(identifiers) > 12:
		return "run `deriba config explain` to list all targets"
	}
	return "Deriba measures the targets " + textfmt.JoinWithConjunction(identifiers, "and")
}

type targetMatcher func(target *TargetSection, identifier string) bool

func identifierMatchesExactly(target *TargetSection, identifier string) bool {
	return target.Identifier == identifier
}

func identifierMatchesIgnoringCase(target *TargetSection, identifier string) bool {
	return strings.EqualFold(target.Identifier, identifier)
}

func nameMatchesExactly(target *TargetSection, identifier string) bool {
	return target.Name == identifier
}

func nameMatchesIgnoringCase(target *TargetSection, identifier string) bool {
	return strings.EqualFold(target.Name, identifier)
}

func (configuration *Configuration) targetsMatching(matches targetMatcher, identifier string) []*TargetSection {
	var found []*TargetSection
	for _, target := range configuration.allTargets {
		if matches(target, identifier) {
			found = append(found, target)
		}
	}
	return found
}

func targetIdentifiers(targets []*TargetSection) []string {
	var identifiers []string
	for _, target := range targets {
		identifiers = append(identifiers, target.Identifier)
	}
	return identifiers
}

// AlertRecipients returns the recipients of all alerts of measured targets, including alertee, without
// duplicates.
func (configuration *Configuration) AlertRecipients() []Recipient {
	var recipients []Recipient
	for _, target := range configuration.MeasuredTargets() {
		for _, alertName := range target.AlertNames {
			if definition, found := configuration.Alerts.Definitions[alertName]; found {
				recipients = appendNewRecipients(recipients, definition.RecipientList)
			}
		}
		if len(target.AlertNames) > 0 {
			recipients = appendNewRecipients(recipients, target.AdditionalRecipients)
		}
	}
	return recipients
}

func appendNewRecipients(recipients []Recipient, candidates []Recipient) []Recipient {
	for _, candidate := range candidates {
		if !slices.Contains(recipients, candidate) {
			recipients = append(recipients, candidate)
		}
	}
	return recipients
}
