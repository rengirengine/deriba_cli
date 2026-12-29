package license

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func testFiles(t *testing.T) Files {
	t.Helper()
	directory := t.TempDir()
	return Files{License: filepath.Join(directory, "config", "license"), Trial: filepath.Join(directory, "state", "trial.json")}
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	err := os.MkdirAll(filepath.Dir(path), 0o700)
	if err == nil {
		err = os.WriteFile(path, []byte(content), 0o600)
	}
	if err != nil {
		t.Fatal(err)
	}
}

const day = 24 * time.Hour

var start = time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)

// startOfDeriba simulates a start of the recorder or the app at the given time.
func startOfDeriba(t *testing.T, files Files, now time.Time) {
	t.Helper()
	err := files.BeginTrial(now)
	if err != nil {
		t.Fatal(err)
	}
}

func TestTheTrial(t *testing.T) {
	_, publicKey := readVector(t)
	end := start.Add(14 * day)
	// Macs can have this time after the battery was empty.
	reset := time.Date(2001, 1, 1, 0, 0, 0, 0, time.UTC)
	tests := map[string]struct {
		starts   []time.Time
		now      time.Time
		want     State
		wantEnds time.Time
	}{
		"before the first start":               {nil, start, StateTrial, time.Time{}},
		"the first moment":                     {[]time.Time{start}, start, StateTrial, end},
		"the last second":                      {[]time.Time{start}, end.Add(-time.Second), StateTrial, end},
		"the end":                              {[]time.Time{start}, end, StateExpired, end},
		"a start each day":                     {[]time.Time{start, start.Add(day), start.Add(13 * day)}, end, StateExpired, end},
		"a start after the end":                {[]time.Time{start, start.Add(20 * day)}, start.Add(20 * day), StateExpired, end},
		"a clock that is behind for a day":     {[]time.Time{start, start.Add(-9 * day)}, start.Add(6 * day), StateTrial, end},
		"a clock that stays behind":            {[]time.Time{start, start.Add(-9 * day)}, start.Add(-3 * day), StateTrial, start.Add(5 * day)},
		"a clock that jumped back just now":    {[]time.Time{start}, start.Add(-day), StateTrial, time.Time{}},
		"a clock that was ahead at the start":  {[]time.Time{start.AddDate(4, 0, 0), start}, end, StateExpired, end},
		"a clock that is ahead for a moment":   {[]time.Time{start, start.AddDate(4, 0, 0)}, start.Add(day), StateTrial, end},
		"an empty battery at the start":        {[]time.Time{reset, start}, start.Add(day), StateTrial, end},
		"an empty battery and no second start": {[]time.Time{reset}, start, StateTrial, time.Time{}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			files := testFiles(t)
			for _, now := range test.starts {
				startOfDeriba(t, files, now)
			}
			status := files.Status(publicKey, test.now)
			if status.State != test.want || !status.TrialEnds.Equal(test.wantEnds) {
				t.Errorf("got %s until %s, want %s until %s", status.State, status.TrialEnds, test.want, test.wantEnds)
			}
		})
	}
}

func TestALicenseEndsTheTrial(t *testing.T) {
	example, publicKey := readVector(t)
	files := testFiles(t)
	startOfDeriba(t, files, start)
	later := start.Add(100 * day)
	_, err := files.Add(example.Key+"x", publicKey)
	if err == nil || files.Status(publicKey, later).State != StateExpired {
		t.Errorf("a wrong key was stored (%v)", err)
	}
	license, err := files.Add(example.Key, publicKey)
	if err != nil || license.Email != "anna@example.com" {
		t.Fatalf("got %+v and the error %v", license, err)
	}
	if status := files.Status(publicKey, later); status != (Status{State: StateLicensed, Email: "anna@example.com"}) {
		t.Errorf("got %+v", status)
	}
}

func TestDamagedFilesLockNobodyOut(t *testing.T) {
	_, publicKey := readVector(t)
	for _, content := range []string{"", "{", `{"began_unix_seconds":"yesterday"}`, `{"began_unix_seconds":[-5]}`, "null"} {
		files := testFiles(t)
		writeFile(t, files.Trial, content)
		if status := files.Status(publicKey, start); status.State != StateTrial {
			t.Errorf("the file of the trial contains %q: got %+v", content, status)
		}
		startOfDeriba(t, files, start)
		if status := files.Status(publicKey, start.Add(14*day)); status.State != StateExpired {
			t.Errorf("the trial after the file %q has no end: %+v", content, status)
		}
		writeFile(t, files.License, content)
		if status := files.Status(publicKey, start.Add(14*day)); status != (Status{State: StateLicensed}) {
			t.Errorf("the license contains %q: got %+v", content, status)
		}
	}
}

func TestALicenseThatCannotBeRead(t *testing.T) {
	_, publicKey := readVector(t)
	files := testFiles(t)
	startOfDeriba(t, files, start)
	// A directory cannot be read as a file, not even by root. Missing read permission would not affect root.
	err := os.MkdirAll(files.License, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if status := files.Status(publicKey, start.Add(14*day)); status != (Status{State: StateLicensed}) {
		t.Errorf("got %+v", status)
	}
}

// The files must be readable even if the administrator has a strict umask, because the recorder for all users
// has a different account.
func TestTheRecorderReadsTheFiles(t *testing.T) {
	defer syscall.Umask(syscall.Umask(0o077))
	example, publicKey := readVector(t)
	files := testFiles(t)
	startOfDeriba(t, files, start)
	_, err := files.Add(example.Key, publicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{files.License, files.Trial} {
		information, err := os.Stat(path)
		if err != nil || information.Mode().Perm() != 0o644 {
			t.Errorf("%s: %v, %v", path, information.Mode(), err)
		}
	}
}
