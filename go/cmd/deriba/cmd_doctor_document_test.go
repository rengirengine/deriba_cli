package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestDoctorDocumentCountsTheProblems(t *testing.T) {
	sections := []doctorSection{
		{
			kind:  doctorSectionPaths,
			title: "Paths",
			items: []doctorItem{{doctorOK, "configuration: a"}, {doctorAbsent, "state directory: b"}},
		},
		{
			kind:  doctorSectionConfiguration,
			title: "Configuration",
			items: []doctorItem{{doctorProblem, "a:1: first\na:2: second"}, {doctorProblem, "data directory b is not writable"}},
			notes: []string{"warning: a:3: third"},
		},
	}
	encoded, err := json.Marshal(newDoctorDocument(sections))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"problem_count":2,"sections":[` +
		`{"kind":"paths","title":"Paths","checks":[` +
		`{"state":"ok","description":"configuration: a"},{"state":"absent","description":"state directory: b"}],"notes":[]},` +
		`{"kind":"configuration","title":"Configuration","checks":[` +
		`{"state":"problem","description":"a:1: first\na:2: second"},{"state":"problem","description":"data directory b is not writable"}],` +
		`"notes":["warning: a:3: third"]}]}`
	if string(encoded) != want {
		t.Fatalf("document:\n%s\nwant:\n%s", encoded, want)
	}
}

// TestDoctorPrintsTheSectionsOfItsReportAsJSON compares the document with the text output. Both must have the
// same sections and the same exit status.
func TestDoctorPrintsTheSectionsOfItsReportAsJSON(t *testing.T) {
	for _, recipient := range []string{"notification", "|/no/such/alert-program"} {
		home := t.TempDir()
		writeConfig(t, home, strings.Replace(fmt.Sprintf(exampleConfig, 9), "to = notification", "to = "+recipient, 1))
		report := runCLIWithShortState(t, home, "doctor")
		r := runCLIWithShortState(t, home, "doctor", "--json")
		if r.exitCode != report.exitCode || r.stderr != "" {
			t.Fatalf("exit code %d and stderr %q, want exit code %d", r.exitCode, r.stderr, report.exitCode)
		}
		var document doctorDocument
		err := json.Unmarshal([]byte(r.stdout), &document)
		if err != nil {
			t.Fatalf("%v:\n%s", err, r.stdout)
		}
		var titles []string
		for _, section := range document.Sections {
			if section.Kind == "" || len(section.Checks) == 0 {
				t.Errorf("section without a kind or checks: %+v", section)
			}
			titles = append(titles, section.Title)
		}
		var reportTitles []string
		for line := range strings.SplitSeq(report.stdout, "\n") {
			if line != "" && !strings.HasPrefix(line, " ") {
				reportTitles = append(reportTitles, line)
			}
		}
		if strings.Join(titles, "\n") != strings.Join(reportTitles, "\n") {
			t.Errorf("sections of the document:\n%s\nwant those of the report:\n%s", strings.Join(titles, "\n"), strings.Join(reportTitles, "\n"))
		}
		if document.ProblemCount != strings.Count(report.stdout, "[!!]") {
			t.Errorf("problem_count is %d, want the number of [!!] marks in\n%s", document.ProblemCount, report.stdout)
		}
	}
}

// TestDoctorKeepsTheLinesOfConfigurationErrors checks that the lines of the errors are indented in the text
// output but not in the document.
func TestDoctorKeepsTheLinesOfConfigurationErrors(t *testing.T) {
	home := t.TempDir()
	writeConfig(t, home, "*** Database ***\nstep = many\npings = few\n*** Targets ***\nprobe = ICMP\n+ A\nhost = 192.0.2.1\n")
	r := runCLIWithShortState(t, home, "doctor")
	if r.exitCode != exitFailure || !strings.Contains(r.stdout, "\n       "+home) {
		t.Errorf("exit code %d, and the second error must be indented:\n%s", r.exitCode, r.stdout)
	}
	r = runCLIWithShortState(t, home, "doctor", "--json")
	var document doctorDocument
	err := json.Unmarshal([]byte(r.stdout), &document)
	if err != nil {
		t.Fatalf("%v:\n%s", err, r.stdout)
	}
	if r.exitCode != exitFailure || document.ProblemCount != 1 {
		t.Errorf("exit code %d and problem_count %d, want 1 and 1", r.exitCode, document.ProblemCount)
	}
	for _, section := range document.Sections {
		if section.Kind != doctorSectionConfiguration {
			continue
		}
		description := section.Checks[0].Description
		if strings.Count(description, "\n") != 1 || !strings.Contains(description, "\n"+home) {
			t.Errorf("description %q, want one line for each of the two errors", description)
		}
	}
}
