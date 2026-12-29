package main

// doctorSectionKind identifies a section in the JSON document independently of its title.
type doctorSectionKind string

const (
	doctorSectionPlatform      doctorSectionKind = "platform"
	doctorSectionPaths         doctorSectionKind = "paths"
	doctorSectionConfiguration doctorSectionKind = "configuration"
	doctorSectionNetwork       doctorSectionKind = "network"
	doctorSectionICMP          doctorSectionKind = "icmp"
	doctorSectionAlertDelivery doctorSectionKind = "alert_delivery"
	doctorSectionDaemon        doctorSectionKind = "daemon"
)

// doctorDocument is the JSON document of `deriba doctor --json`. Its fields are sorted by their JSON names.
type doctorDocument struct {
	// ProblemCount is the number of checks with the state problem.
	ProblemCount int                     `json:"problem_count"`
	Sections     []doctorSectionDocument `json:"sections"`
}

type doctorSectionDocument struct {
	// Kind is platform, paths, configuration, network, icmp, alert_delivery or daemon.
	Kind   doctorSectionKind     `json:"kind"`
	Title  string                `json:"title"`
	Checks []doctorCheckDocument `json:"checks"`
	Notes  []string              `json:"notes"`
}

type doctorCheckDocument struct {
	// State is ok, absent or problem.
	State       doctorStatus `json:"state"`
	Description string       `json:"description"`
}

func newDoctorDocument(sections []doctorSection) doctorDocument {
	document := doctorDocument{
		Sections: []doctorSectionDocument{},
	}
	for _, section := range sections {
		sectionDocument := doctorSectionDocument{
			Kind:   section.kind,
			Title:  section.title,
			Checks: []doctorCheckDocument{},
			Notes:  emptyWhenNil(section.notes),
		}
		for _, item := range section.items {
			sectionDocument.Checks = append(sectionDocument.Checks, doctorCheckDocument{State: item.status, Description: item.text})
			if item.status == doctorProblem {
				document.ProblemCount++
			}
		}
		document.Sections = append(document.Sections, sectionDocument)
	}
	return document
}
