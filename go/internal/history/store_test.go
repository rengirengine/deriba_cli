package history

import (
	"errors"
	"math"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"

	"deriba/internal/jsonvalue"
	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

func TestAMinuteHasARowInEachFile(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	direct := statisticsOf(t, 10, 12, lost)
	behind := statisticsOf(t, 5, 6, 7)
	minute := minuteOfRouter(start, 5, []string{"192.0.2.5", "192.0.2.50"}, behind)
	minute.Targets[0].Address = "2620:fe::fe"
	minute.Targets[0].Statistics = direct
	minute.Targets = append(minute.Targets, minuteOfTarget(start, "Office.VPN", behind).Targets...)
	sample := wifiSample()
	minute.Link = &sample
	write(t, store, minute)

	window := Window{StartedAt: start, EndedAt: start.Add(minuteLength), RowLength: minuteLength}
	now := start.Add(minutes(3))
	target, targetError := store.ReadTarget(quad9, window, now)
	otherTarget, otherTargetError := store.ReadTarget("Office.VPN", window, now)
	router, routerError := store.ReadRouter(quad9, 5, window, now)
	link, linkError := store.ReadLink(window, now)
	err := errors.Join(targetError, otherTargetError, routerError, linkError)
	if err != nil {
		t.Fatal(err)
	}
	rowOf := func(address string, statistics record.Statistics) Row {
		statistics.MeasuredSeconds = jsonvalue.Rounded(statistics.MeasuredSeconds)
		statistics.LossPercent = jsonvalue.Rounded(statistics.LossPercent)
		return Row{StartedAt: start, Address: address, Statistics: statistics}
	}
	if got, want := text(target.Rows), text([]Row{rowOf("2620:fe::fe", direct)}); got != want {
		t.Errorf("the rows of the target are %s, want %s", got, want)
	}
	if got, want := text(otherTarget.Rows), text([]Row{rowOf("9.9.9.9", behind)}); got != want {
		t.Errorf("the rows of the other target are %s, want %s", got, want)
	}
	if got, want := text(router.Rows), text([]Row{rowOf("192.0.2.5", behind)}); got != want {
		t.Errorf("the rows of the router are %s, want %s", got, want)
	}
	if got, want := text(link.Rows), text([]LinkRow{newLinkRow(start, sample)}); got != want {
		t.Errorf("the rows of the link are %s, want %s", got, want)
	}
}

func TestASeriesWithoutPingsHasARowOnlyIfItWasBlocked(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	withoutPings := statisticsOf(t)
	blocked := statisticsOfPings(t, []sampler.Ping{{
		TargetIdentifier: quad9,
		SentAt:           start,
		Interval:         minuteLength,
		Outcome:          sampler.OutcomeDiscarded,
		Reason:           sampler.ReasonBlocked,
		Message:          "sendto: operation not permitted",
	}})
	write(t, store, minuteOfTarget(start, quad9, withoutPings))
	_, err := store.ReadTarget(quad9, Window{}, start)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the error is %v, want a missing file after a minute without pings", err)
	}
	writeAnswers(t, store, start, 10)
	write(t, store, minuteOfTarget(start.Add(minutes(1)), quad9, blocked))
	write(t, store, minuteOfTarget(start.Add(minutes(2)), quad9, withoutPings))
	// A minute without pings must not overwrite the earlier result.
	write(t, store, minuteOfTarget(start, quad9, withoutPings))
	rows := read(t, store, start, start.Add(minutes(3)), minuteLength).Rows
	if got := medians(rows); !slices.Equal(got, []float64{10, -1, -1}) {
		t.Errorf("the medians are %v, want 10 and two unknown ones", got)
	}
	reasons := []sampler.Reason{rows[0].Reason, rows[1].Reason, rows[2].Reason}
	if !slices.Equal(reasons, []sampler.Reason{"", sampler.ReasonBlocked, ""}) {
		t.Errorf("the reasons are %q, want the second minute to be blocked", reasons)
	}
	if rows[1].Message != "" {
		t.Errorf("the message is %q, want none, because it is not stored", rows[1].Message)
	}
}

func TestARouterGetsItsFileWithItsFirstAnswer(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	silent := statisticsOf(t, lost, lost)
	write(t, store, minuteOfRouter(start, 5, nil, silent))
	window := Window{StartedAt: start, EndedAt: start.Add(minutes(3)), RowLength: minuteLength}
	_, err := store.ReadRouter(quad9, 5, window, start)
	if !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the error is %v, want a missing file for a router that never answered", err)
	}
	write(t, store, minuteOfRouter(start.Add(minutes(1)), 5, []string{"192.0.2.5"}, statisticsOf(t, 10, lost)))
	write(t, store, minuteOfRouter(start.Add(minutes(2)), 5, nil, silent))
	series, err := store.ReadRouter(quad9, 5, window, start.Add(minutes(5)))
	if err != nil {
		t.Fatal(err)
	}
	var lostPings []int
	var addresses []string
	for _, row := range series.Rows {
		lostPings = append(lostPings, row.Lost)
		addresses = append(addresses, row.Address)
	}
	if !slices.Equal(lostPings, []int{0, 1, 2}) || !slices.Equal(addresses, []string{"", "192.0.2.5", ""}) {
		t.Errorf("the lost pings are %v and the addresses %q, want a gap, the answer and the silent minute", lostPings, addresses)
	}
}

func TestTheOtherFilesAreWrittenAfterAnError(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	answered := statisticsOf(t, 10)
	minute := minuteOfRouter(start, 5, []string{"192.0.2.5"}, answered)
	minute.Targets[0].Statistics = answered
	minute.Targets[0].TargetIdentifier = "Damaged"
	minute.Targets = append(minute.Targets, minuteOfTarget(start, "Folder", answered).Targets...)
	minute.Targets = append(minute.Targets, minuteOfTarget(start, quad9, answered).Targets...)
	sample := wifiSample()
	minute.Link = &sample
	damagedPath := store.targetFile("Damaged").path
	folderPath := store.targetFile("Folder").path
	err := errors.Join(os.MkdirAll(folderPath, 0o755), os.WriteFile(damagedPath, []byte("damaged"), 0o644))
	if err != nil {
		t.Fatal(err)
	}
	err = store.WriteMinutes(minute)
	if err == nil || !strings.Contains(err.Error(), damagedPath) || !strings.Contains(err.Error(), folderPath) {
		t.Errorf("the error is %v, want one that contains both paths", err)
	}
	window := Window{StartedAt: start, EndedAt: start.Add(minuteLength), RowLength: minuteLength}
	target, targetError := store.ReadTarget(quad9, window, start)
	router, routerError := store.ReadRouter("Damaged", 5, window, start)
	link, linkError := store.ReadLink(window, start)
	err = errors.Join(targetError, routerError, linkError)
	if err != nil {
		t.Fatal(err)
	}
	if len(target.Rows) != 1 || len(router.Rows) != 1 || len(link.Rows) != 1 {
		t.Errorf("the rows are %v, %v and %v, want one in each of the other files", target.Rows, router.Rows, link.Rows)
	}
}

// refuse makes a file unusable until allow is called. A symbolic link to itself cannot be opened, even by
// root.
func refuse(t *testing.T, path string) (allow func()) {
	t.Helper()
	movedPath := path + ".moved"
	err := os.Rename(path, movedPath)
	isNew := errors.Is(err, os.ErrNotExist)
	if isNew {
		err = os.MkdirAll(filepath.Dir(path), 0o755)
	}
	err = errors.Join(err, os.Symlink(path, path))
	if err != nil {
		t.Fatal(err)
	}
	return func() {
		err := os.Remove(path)
		if err == nil && !isNew {
			err = os.Rename(movedPath, path)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestRefusedMinutesAreWrittenLater(t *testing.T) {
	writeRefused := func(store *Store, from int, until int) {
		for index := from; index < until; index++ {
			err := store.WriteMinutes(minuteOfTarget(start.Add(minutes(index)), quad9, statisticsOf(t, float64(index))))
			if err == nil {
				t.Fatal("a minute was written to the refused file")
			}
			// Ignore this error, because the first hour of the unusable file cannot be finished either.
			_ = store.FinishHours(start.Add(minutes(index + 1)))
		}
	}
	for _, isNew := range []bool{true, false} {
		for _, isFollowed := range []bool{true, false} {
			store := NewStore(t.TempDir(), safefile.Skip)
			if !isNew {
				writeAnswers(t, store, start.Add(minutes(10)), 10)
			}
			allow := refuse(t, store.TargetPath(quad9))
			writeRefused(store, 50, 70)
			allow()
			if isFollowed {
				writeAnswers(t, store, start.Add(minutes(70)), 70)
			} else {
				err := store.Sync()
				if err != nil {
					t.Fatal(err)
				}
			}
			finishHours(t, store, start.Add(minutes(70)))
			got := medians(read(t, store, start.Add(minutes(50)), start.Add(minutes(70)), minuteLength).Rows)
			for index, median := range got {
				if median != float64(50+index) {
					t.Errorf("new file: %v, followed: %v: the minutes have the medians %v, want 50 to 69", isNew, isFollowed, got)
					break
				}
			}
			row, _ := hourRow(t, store, start)
			want := 10
			if !isNew {
				want++
			}
			if row.Sent != want || len(store.waiting) != 0 {
				t.Errorf("new file: %v, followed: %v: the hour has %d pings and %d files wait, want %d and none",
					isNew, isFollowed, row.Sent, len(store.waiting), want)
			}
		}
	}
}

func TestTheOldestRefusedMinutesAreLost(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	allow := refuse(t, store.TargetPath(quad9))
	var refused []record.Minute
	for index := range longestWait + 30 {
		refused = append(refused, minuteOfTarget(start.Add(minutes(index)), quad9, statisticsOf(t, 10)))
	}
	err := store.WriteMinutes(refused...)
	if err == nil {
		t.Fatal("a minute was written to the refused file")
	}
	allow()
	err = store.Sync()
	if err != nil {
		t.Fatal(err)
	}
	rows := read(t, store, start, start.Add(minutes(longestWait+30)), minuteLength).Rows
	if rows[29].hasPings() || !rows[30].hasPings() || !rows[len(rows)-1].hasPings() {
		t.Errorf("the minutes 29, 30 and the last one have pings: %v, %v and %v, want only the last six hours",
			rows[29].hasPings(), rows[30].hasPings(), rows[len(rows)-1].hasPings())
	}
}

// The file of a router is created after its first response. Later pings must be stored even if the file
// cannot be created yet.
func TestARouterThatWaitsForItsFile(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	allow := refuse(t, store.RouterPath(quad9, 5))
	// refuse has created a symbolic link instead of the file.
	err := store.WriteMinutes(
		minuteOfRouter(start, 5, []string{"192.0.2.5"}, statisticsOf(t, 10)),
		minuteOfRouter(start.Add(minutes(1)), 5, nil, statisticsOf(t, lost)),
	)
	if err == nil {
		t.Fatal("a minute was written to the refused file")
	}
	allow()
	write(t, store, minuteOfRouter(start.Add(minutes(2)), 5, nil, statisticsOf(t, lost)))
	summary, err := store.SummarizeRouter(quad9, 5, start, start.Add(minutes(3)), start.Add(minutes(5)))
	if err != nil {
		t.Fatal(err)
	}
	if summary.Sent != 3 || summary.Lost != 2 {
		t.Errorf("the router has %d pings and lost %d, want 3 and 2", summary.Sent, summary.Lost)
	}
}

func TestALaterResultReplacesAMinute(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	for index := range 3 {
		writeAnswers(t, store, start.Add(minutes(index)), 10, 11, 12)
	}
	writeAnswers(t, store, start.Add(minutes(1)), 20)
	rows := read(t, store, start, start.Add(minutes(3)), minuteLength).Rows
	if got := medians(rows); !slices.Equal(got, []float64{11, 20, 11}) || rows[1].Sent != 1 {
		t.Errorf("the medians are %v and the minute has %d pings, want the later result alone", got, rows[1].Sent)
	}
}

func TestDeletedFilesAreForgotten(t *testing.T) {
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	writeAnswers(t, store, start, 10)
	err := os.RemoveAll(filepath.Join(directory, "history", "targets"))
	if err != nil {
		t.Fatal(err)
	}
	err = errors.Join(store.FinishHours(start.Add(hourLength)), store.Sync())
	if err != nil {
		t.Errorf("the error is %v, want none for a file that somebody deleted", err)
	}
	if len(store.unfinishedHours) != 0 || len(store.changedPaths) != 0 {
		t.Errorf("the store still knows %v and %v", store.unfinishedHours, store.changedPaths)
	}
	writeAnswers(t, store, start.Add(hourLength), 20)
	if series := read(t, store, start, start.Add(2*hourLength), hourLength); !series.DataStartedAt.Equal(start.Add(hourLength)) {
		t.Errorf("the data starts at %v, want the first minute of the new file", series.DataStartedAt)
	}
}

func TestTheStoreTriesAgainAfterAnError(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, 10)
	write(t, store, minuteOfTarget(start, "Office.VPN", statisticsOf(t, 20)))
	path := store.TargetPath(quad9)
	allow := refuse(t, path)
	for function, err := range map[string]error{"FinishHours": store.FinishHours(start.Add(hourLength)), "Sync": store.Sync()} {
		if err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("%s returned the error %v, want one that contains the path", function, err)
		}
	}
	if len(store.unfinishedHours) != 1 || len(store.changedPaths) != 1 {
		t.Errorf("the store remembers %v and %v, want the file that failed", store.unfinishedHours, store.changedPaths)
	}
	allow()
	err := errors.Join(store.FinishHours(start.Add(hourLength)), store.Sync())
	if err != nil {
		t.Fatal(err)
	}
	if _, isWritten := hourRow(t, store, start); !isWritten || len(store.unfinishedHours) != 0 || len(store.changedPaths) != 0 {
		t.Errorf("the hour has a row: %v, and the store remembers %v and %v, want nothing left to do",
			isWritten, store.unfinishedHours, store.changedPaths)
	}
}

func TestSyncIsNecessaryAfterEachChange(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	path := store.targetFile(quad9).path
	writeAnswers(t, store, start, 10)
	if !store.changedPaths[path] {
		t.Error("the store does not remember the file after a minute")
	}
	err := store.Sync()
	if err != nil || len(store.changedPaths) != 0 {
		t.Errorf("the error is %v and the store still remembers %v", err, store.changedPaths)
	}
	finishHours(t, store, start.Add(hourLength))
	if !store.changedPaths[path] {
		t.Error("the store does not remember the file after an hour")
	}
}

func countOpenFiles(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir("/dev/fd")
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func TestNoFileStaysOpen(t *testing.T) {
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	writeAnswers(t, store, start, 10)
	err := os.WriteFile(store.TargetPath("Damaged"), []byte("damaged"), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	storeOfDamagedFile := NewStore(directory, safefile.Skip)
	// Disable garbage collection, because it also closes files and would hide a leak.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	before := countOpenFiles(t)
	for index := range 10 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
		write(t, store, minuteOfRouter(start, index, []string{"192.0.2.5"}, statisticsOf(t, 10)))
		finishHours(t, store, start.Add(hourLength))
		read(t, store, start, start.Add(hourLength), minuteLength)
		err := store.Sync()
		if err != nil {
			t.Fatal(err)
		}
		err = storeOfDamagedFile.WriteMinutes(minuteOfTarget(start, "Damaged", statisticsOf(t, 10)))
		if err == nil {
			t.Fatal("the damaged file was accepted")
		}
	}
	if after := countOpenFiles(t); after > before {
		t.Errorf("%d files are open, want %d", after, before)
	}
}

func TestReadersDuringTheWriting(t *testing.T) {
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	versions := []record.Statistics{statisticsOf(t, 10, 11, 12), statisticsOf(t, 20, 21, lost)}
	var texts []string
	for _, statistics := range versions {
		row := decodeStatistics(storedRow{startedAt: start, values: encodeStatistics(Row{Address: "9.9.9.9", Statistics: statistics})})
		texts = append(texts, text(row))
	}
	isWritten := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			// Use a separate store, as another process would.
			reader := NewStore(directory, safefile.Skip)
			for isRunning := true; isRunning; {
				select {
				case <-isWritten:
					isRunning = false
				default:
				}
				window := Window{StartedAt: start, EndedAt: start.Add(minutes(61)), RowLength: minuteLength}
				series, err := reader.ReadTarget(quad9, window, start.Add(minutes(100)))
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					t.Error(err)
					return
				}
				for _, row := range series.Rows {
					row.StartedAt = start
					if row.hasPings() && !slices.Contains(texts, text(row)) {
						t.Errorf("a reader got the row %+v, which nobody wrote", row)
						return
					}
				}
			}
		})
	}
	for attempt := range 40 {
		for index := range 61 {
			write(t, store, minuteOfTarget(start.Add(minutes(index)), quad9, versions[(attempt+index)%2]))
		}
		finishHours(t, store, start.Add(hourLength))
	}
	close(isWritten)
	readers.Wait()
	if rows := read(t, store, start, start.Add(minutes(61)), minuteLength).Rows; len(rows) != 61 || math.IsNaN(rows[60].MedianMilliseconds) {
		t.Errorf("%d rows, want 61 that are known", len(rows))
	}
}
