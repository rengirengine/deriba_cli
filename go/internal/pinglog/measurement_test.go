package pinglog

import (
	"testing"
	"time"
)

func TestTheMeasurementBeforeAMoment(t *testing.T) {
	target := func(change func(target *TargetDocument)) TargetDocument {
		changed := exampleTargets[0]
		change(&changed)
		return changed
	}
	first := target(func(*TargetDocument) {})
	slower := target(func(target *TargetDocument) { target.IntervalSeconds = 10 })
	otherHost := target(func(target *TargetDocument) { target.Host = "192.0.2.1" })
	otherProbe := target(func(target *TargetDocument) { target.ProbeType = "TCPPing" })
	otherSetting := target(func(target *TargetDocument) { target.Settings = map[string]string{"packetsize": "1000", "tos": "0"} })
	cases := []struct {
		name string
		// lists contains the target at intervals of ten seconds. An empty document stands for a list without the
		// target.
		lists []TargetDocument
		// moment and wantStart are in seconds. A negative wantStart stands for a zero StartedAt.
		moment    float64
		want      TargetDocument
		wantStart float64
	}{
		{"one way", []TargetDocument{first, first}, 100, first, -1},
		{"another pace", []TargetDocument{first, slower}, 100, slower, -1},
		{"another host", []TargetDocument{first, otherHost, otherHost}, 100, otherHost, 10},
		{"another probe", []TargetDocument{first, otherProbe}, 100, otherProbe, 10},
		{"another setting", []TargetDocument{first, otherSetting}, 100, otherSetting, 10},
		{"two changes", []TargetDocument{first, otherHost, first}, 100, first, 20},
		{"before the change", []TargetDocument{first, otherHost}, 10, first, -1},
		{"immediately after the change", []TargetDocument{first, otherHost}, 10.001, otherHost, 10},
		{"between two changes", []TargetDocument{first, otherHost, otherProbe}, 15, otherHost, 10},
		{"a target that was removed for a time", []TargetDocument{first, {}, first}, 100, first, -1},
		{"a target that returned with another host", []TargetDocument{first, {}, otherHost}, 100, otherHost, 20},
		{"a target that was removed", []TargetDocument{first, otherHost, {}}, 100, otherHost, 10},
	}
	for _, testCase := range cases {
		var lists []*TargetsRecord
		for index, document := range testCase.lists {
			documents := []TargetDocument{exampleTargets[1]}
			if document.TargetIdentifier != "" {
				documents = append(documents, document)
			}
			lists = append(lists, NewTargetsRecord(documents, atSecond(float64(10*index))))
		}
		got, isKnown := MeasurementBefore(lists, first.TargetIdentifier, atSecond(testCase.moment))
		wantStart := time.Time{}
		if testCase.wantStart >= 0 {
			wantStart = atSecond(testCase.wantStart)
		}
		if !isKnown || !got.Target.IsMeasuredAs(testCase.want) || !got.StartedAt.Equal(wantStart) {
			t.Errorf("%s: got %+v since %v, want %+v since %v", testCase.name, got.Target, got.StartedAt, testCase.want, wantStart)
		}
	}
	lists := []*TargetsRecord{NewTargetsRecord(exampleTargets[1:], atSecond(0)), NewTargetsRecord(exampleTargets, atSecond(20))}
	for _, second := range []float64{0, 10, 20} {
		got, isKnown := MeasurementBefore(lists, first.TargetIdentifier, atSecond(second))
		if isKnown {
			t.Errorf("got %+v before second %v, although the first measurement began later", got, second)
		}
	}
}
