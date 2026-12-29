package main

import (
	"testing"
	"time"

	"deriba/internal/company"
	"deriba/internal/repair"
	"deriba/internal/system/fakemac"
)

// connectWithMeasurements connects a computer that has measured the last hour, including an outage.
func connectWithMeasurements(t *testing.T, server *testCompany) *companyContact {
	t.Helper()
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfRoot)
	computer := computerAtHome(time.Now().Truncate(time.Minute).Add(-time.Hour))
	computer.loseInternet(1800, 2100)
	home := computer.install(t)
	requireSuccess(t, runCLI(t, home, "connect", server.URL+"/join/GOOD-CODE"))
	return newCompanyContact(openTestDesk(t, home), func(err error) { t.Error(err) })
}

func changeCompanyState(t *testing.T, contact *companyContact, change func(state *company.State)) {
	t.Helper()
	path := companyStatePath(contact.desk.invocation)
	state := company.ReadState(path)
	change(&state)
	err := state.Write(path, nil)
	if err != nil {
		t.Fatal(err)
	}
}

// The computer slept on the way to the office. In the second contact from there, the details are due, but
// the time in the office has only begun.
func TestAComputerArrivesInAnOfficeAfterAPause(t *testing.T) {
	server := startTestCompany(t)
	contact := connectWithMeasurements(t, server)
	changeCompanyState(t, contact, func(state *company.State) {
		atHome := time.Now().Add(-50 * time.Minute).Unix()
		state.LastContactUnixSeconds, state.ProblemsUntilUnixSeconds, state.MinutesUntilUnixSeconds = atHome, atHome, atHome
	})
	server.reply.WantsDetails = true
	for range 3 {
		contactOnce(t, contact)
	}
	if len(server.reports) != 3 || len(server.last().Minutes) != 0 {
		t.Fatalf("the company got %d reports, the last one with %d minutes", len(server.reports), len(server.last().Minutes))
	}
	arrived := time.Now().Add(-20 * time.Minute).Unix()
	changeCompanyState(t, contact, func(state *company.State) {
		state.OfficeSinceUnixSeconds, state.ProblemsUntilUnixSeconds = arrived, arrived
	})
	contactOnce(t, contact)
	minutes := server.last().Minutes
	if len(minutes) == 0 || minutes[0].Minute < arrived/60 {
		t.Errorf("the company got the minutes %+v of an office since minute %d", minutes, arrived/60)
	}
}

func TestAComputerCorrectsItsClock(t *testing.T) {
	server := startTestCompany(t)
	contact := connectWithMeasurements(t, server)
	changeCompanyState(t, contact, func(state *company.State) {
		ahead := time.Now().Add(72 * time.Hour).Unix()
		state.WantsDetails, state.LastContactUnixSeconds = true, time.Now().Add(-50*time.Minute).Unix()
		state.OfficeSinceUnixSeconds, state.ProblemsUntilUnixSeconds, state.MinutesUntilUnixSeconds = ahead, ahead, ahead
	})
	server.reply.WantsDetails = true
	contactOnce(t, contact)
	state := company.ReadState(companyStatePath(contact.desk.invocation))
	if now := time.Now().Unix(); max(state.OfficeSinceUnixSeconds, state.ProblemsUntilUnixSeconds, state.MinutesUntilUnixSeconds) > now {
		t.Errorf("after the correction, the company gets nothing for a long time: %+v at %d", state, now)
	}
}

// The clock was 50 minutes behind during the last contact. The computer has been in the office for 10 minutes,
// and it lost the internet at home before.
func TestAClockThatWasBehindRevealsNothingFromHome(t *testing.T) {
	server := startTestCompany(t)
	contact := connectWithMeasurements(t, server)
	now := time.Now()
	changeCompanyState(t, contact, func(state *company.State) {
		reported := now.Add(-2 * time.Minute).Unix()
		state.WantsDetails, state.LastContactUnixSeconds = true, now.Add(-50*time.Minute).Unix()
		state.OfficeSinceUnixSeconds = now.Add(-10 * time.Minute).Unix()
		state.ProblemsUntilUnixSeconds, state.MinutesUntilUnixSeconds = reported, reported
	})
	server.reply.WantsDetails = true
	contactOnce(t, contact)
	changeCompanyState(t, contact, func(state *company.State) { state.ProblemsUntilUnixSeconds -= 300 })
	contactOnce(t, contact)
	report := server.last()
	for _, problem := range report.Problems {
		if !problem.IsPrivate {
			t.Errorf("the company got a problem from home: %+v", problem)
		}
	}
	for _, minute := range report.Minutes {
		if minute.Minute < now.Add(-10*time.Minute).Unix()/60 {
			t.Fatalf("the company got the minute %+v from home", minute)
		}
	}
}

func TestALongReportEndsAtTheSameMinuteForAllTargets(t *testing.T) {
	const targets, minutesOfDay = 8, 1440
	var minutes []company.Minute
	for target := range targets {
		for minute := range minutesOfDay {
			minutes = append(minutes, company.Minute{Target: string(rune('A' + target)), Minute: int64(minute)})
		}
	}
	first, latest := firstMinutes(minutes, minutesOfDay*60)
	if len(first) > mostMinutesInReport || latest != mostMinutesInReport/targets*60 {
		t.Fatalf("got %d minutes until second %d", len(first), latest)
	}
	counts := map[string]int{}
	for _, minute := range first {
		counts[minute.Target]++
	}
	if len(counts) != targets || counts["H"] != counts["A"] {
		t.Errorf("the targets do not end at the same time: %v", counts)
	}
	short, latest := firstMinutes(first[:100], 6000)
	if len(short) != 100 || latest != 6000 {
		t.Errorf("a short list changed: %d minutes until second %d", len(short), latest)
	}
}
