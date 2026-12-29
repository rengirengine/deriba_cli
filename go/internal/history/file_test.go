package history

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"math"
	"os"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/record"
	"deriba/internal/safefile"
	"deriba/internal/sampler"
)

func TestTheHeaderOfAFile(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	minute := minuteOfRouter(start.Add(minutes(7)), 5, []string{"192.0.2.5"}, statisticsOf(t, 20))
	minute.Targets[0].Statistics = statisticsOf(t, 10)
	sample := wifiSample()
	minute.Link = &sample
	write(t, store, minute)
	sizes := func(minuteRows int, rowBytes int) string {
		return fmt.Sprintf(`"minute_seconds":%d,"minute_rows":%d,"hour_rows":43800,"row_bytes":%d,"first_minute_unix_seconds":%d}`,
			int(minuteLength.Seconds()), minuteRows, rowBytes, start.Add(minutes(7)).Unix())
	}
	wantByPath := map[string]string{
		"/targets/Internet.Quad9.history":    `{"format":1,"content":"target","target_identifier":"Internet.Quad9","hop_number":0,` + sizes(129600, 148),
		"/routers/Internet.Quad9/05.history": `{"format":1,"content":"router","target_identifier":"Internet.Quad9","hop_number":5,` + sizes(43200, 148),
		"/link.history":                      `{"format":1,"content":"link","target_identifier":"","hop_number":0,` + sizes(129600, 42),
	}
	for path, want := range wantByPath {
		content := readFile(t, store.directory+path)
		if got := string(content[:512]); got != fmt.Sprintf("%-511s\n", want) {
			t.Errorf("%s begins with %q, want %q", path, got, want)
		}
	}
}

func TestTheBytesOfARow(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	startedAt := start.Add(hourLength + minutes(7))
	statistics := record.Statistics{
		Sent:                     60,
		Lost:                     3,
		NotSent:                  2,
		MeasuredSeconds:          62,
		LossPercent:              8.065,
		Reason:                   sampler.ReasonNoRoute,
		MedianMilliseconds:       14.125,
		JitterMilliseconds:       0.75,
		FastestMilliseconds:      12.5,
		SlowestMilliseconds:      31.25,
		DistributionMilliseconds: []float64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20},
	}
	write(t, store, minuteOfTarget(startedAt, quad9, statistics))
	finishHours(t, store, start.Add(2*hourLength))
	content := readFile(t, store.directory+"/targets/Internet.Quad9.history")
	if want := 512 + (129600+43800)*148; len(content) != want {
		t.Fatalf("the file has %d bytes, want %d", len(content), want)
	}
	minuteSeconds := int64(minuteLength.Seconds())
	placeOfMinute := startedAt.Unix() / minuteSeconds % 129600
	placeOfHour := startedAt.Unix() / (60 * minuteSeconds) % 43800
	rows := map[string][]byte{
		"minute": content[512+placeOfMinute*148:][:148],
		"hour":   content[512+(129600+placeOfHour)*148:][:148],
	}
	starts := map[string]time.Time{"minute": startedAt, "hour": start.Add(hourLength)}
	for name, row := range rows {
		number := func(offset int) uint32 {
			return binary.LittleEndian.Uint32(row[offset:])
		}
		float := func(offset int) float32 {
			return math.Float32frombits(number(offset))
		}
		if got := int64(binary.LittleEndian.Uint64(row)); got != starts[name].Unix() {
			t.Errorf("the %s starts at %d, want %d", name, got, starts[name].Unix())
		}
		if got := row[8:24]; !bytes.Equal(got, []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 255, 255, 9, 9, 9, 9}) {
			t.Errorf("the address of the %s is %v", name, got)
		}
		if number(24) != 60 || number(28) != 3 || number(32) != 2 {
			t.Errorf("the counts of the %s are %d, %d and %d", name, number(24), number(28), number(32))
		}
		numbers := []float32{float(36), float(40), float(44), float(48), float(52), float(56)}
		if !slices.Equal(numbers, []float32{62, 8.065, 14.125, 0.75, 12.5, 31.25}) {
			t.Errorf("the numbers of the %s are %v", name, numbers)
		}
		for index := range 20 {
			if got := float(60 + 4*index); got != float32(index+1) {
				t.Errorf("value %d in the distribution of the %s is %v", index, name, got)
			}
		}
		if !bytes.Equal(row[140:144], []byte{5, 0, 0, 0}) {
			t.Errorf("the reason of the %s is %v, want 5 and three zeros", name, row[140:144])
		}
		if number(144) != crc32.ChecksumIEEE(row[:144]) {
			t.Errorf("the checksum of the %s is wrong", name)
		}
	}
}

func TestTheBytesOfALinkRow(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	withTunnel := wifiSample()
	withTunnel.TunnelInterfaceNames = []string{"utun4"}
	withoutNoise := wifiSample()
	withoutNoise.WiFi.NoiseDBm = math.NaN()
	secondMinute := start.Add(minuteLength)
	write(t, store, record.Minute{StartedAt: start, Link: &withTunnel})
	write(t, store, record.Minute{StartedAt: secondMinute, Link: &withoutNoise})
	finishHours(t, store, start.Add(hourLength))
	content := readFile(t, store.directory+"/link.history")
	if want := 512 + (129600+43800)*42; len(content) != want {
		t.Fatalf("the file has %d bytes, want %d", len(content), want)
	}
	minuteSeconds := int64(minuteLength.Seconds())
	unknown := float32(math.NaN())
	cases := []struct {
		name         string
		place        int64
		startedAt    time.Time
		numbers      []float32
		knownMinutes []byte
	}{
		{"first minute", start.Unix() / minuteSeconds % 129600, start, []float32{1200, 300.5, -51, -92, 866.7, 1}, []byte{1, 1, 1, 1, 1, 1}},
		{"second minute", secondMinute.Unix() / minuteSeconds % 129600, secondMinute, []float32{1200, 300.5, -51, unknown, 866.7, 0}, []byte{1, 1, 1, 0, 1, 1}},
		{"hour", 129600 + start.Unix()/(60*minuteSeconds)%43800, start, []float32{1200, 300.5, -51, -92, 866.7, 0.5}, []byte{2, 2, 2, 1, 2, 2}},
	}
	for _, testCase := range cases {
		row := content[512+testCase.place*42:][:42]
		want := binary.LittleEndian.AppendUint64(nil, uint64(testCase.startedAt.Unix()))
		for _, number := range testCase.numbers {
			want = binary.LittleEndian.AppendUint32(want, math.Float32bits(number))
		}
		want = append(want, testCase.knownMinutes...)
		want = binary.LittleEndian.AppendUint32(want, crc32.ChecksumIEEE(want))
		if !bytes.Equal(row, want) {
			t.Errorf("the row of the %s is %v, want %v", testCase.name, row, want)
		}
	}
}

func TestAFileThatDoesNotFitStaysAsItIs(t *testing.T) {
	contentWith := func(change func(header *header)) []byte {
		file := NewStore(t.TempDir(), safefile.Skip).targetFile(quad9)
		change(&file.header)
		createWithRings(t, file, 3, 3)
		return readFile(t, file.path)
	}
	valid := contentWith(func(*header) {})
	contents := map[string][]byte{
		"another format":            contentWith(func(header *header) { header.Format = 2 }),
		"another content":           contentWith(func(header *header) { header.Content = routerContent }),
		"another length of minute":  contentWith(func(header *header) { header.MinuteSeconds++ }),
		"another length of rows":    contentWith(func(header *header) { header.RowBytes = 40 }),
		"a ring without places":     append([]byte(strings.Replace(string(valid[:512]), `"minute_rows":3`, `"minute_rows":0`, 1)), valid[512:]...),
		"a header that is not JSON": append([]byte("x"), valid[1:]...),
		"half a header":             valid[:300],
		"nothing":                   nil,
	}
	for name, content := range contents {
		t.Run(name, func(t *testing.T) {
			store := NewStore(t.TempDir(), safefile.Skip)
			writeAnswers(t, store, start, 10)
			path := store.targetFile(quad9).path
			err := os.WriteFile(path, content, 0o644)
			if err != nil {
				t.Fatal(err)
			}
			_, readError := store.ReadTarget(quad9, Window{StartedAt: start, EndedAt: start.Add(hourLength)}, start)
			errorsOfStore := map[string]error{
				"ReadTarget":   readError,
				"WriteMinutes": store.WriteMinutes(minuteOfTarget(start, quad9, statisticsOf(t, 20))),
				"FinishHours":  store.FinishHours(start.Add(hourLength)),
			}
			for function, err := range errorsOfStore {
				if err == nil || errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "Deriba cannot use the file "+path+" with stored measurements, because its ") {
					t.Errorf("%s returned the error %v, want one that contains the path and the reason", function, err)
				}
			}
			if !bytes.Equal(readFile(t, path), content) {
				t.Error("the content of the file changed")
			}
		})
	}
}

func TestAMissingFile(t *testing.T) {
	directory := t.TempDir()
	store := NewStore(directory, safefile.Skip)
	window := Window{StartedAt: start, EndedAt: start.Add(hourLength), RowLength: minuteLength}
	_, targetError := store.ReadTarget(quad9, window, start)
	_, routerError := store.ReadRouter(quad9, 5, window, start)
	_, linkError := store.ReadLink(window, start)
	for _, err := range []error{targetError, routerError, linkError} {
		if !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the error is %v, want one that matches os.ErrNotExist", err)
		}
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Errorf("the readers created %v (%v), want nothing", entries, err)
	}
}

// offsetOfMinute returns the position of a minute row in the file of quad9.
func offsetOfMinute(t *testing.T, store *Store, startedAt time.Time) int64 {
	t.Helper()
	opened, err := store.targetFile(quad9).open(os.O_RDONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	return headerBytes + opened.minutes.place(startedAt)*statisticsRowBytes
}

// changeRow modifies the bytes of a minute row in the file of quad9.
func changeRow(t *testing.T, store *Store, startedAt time.Time, change func(encoded []byte)) {
	t.Helper()
	opened, err := os.OpenFile(store.targetFile(quad9).path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	encoded := make([]byte, statisticsRowBytes)
	offset := offsetOfMinute(t, store, startedAt)
	_, err = opened.ReadAt(encoded, offset)
	if err != nil {
		t.Fatal(err)
	}
	change(encoded)
	_, err = opened.WriteAt(encoded, offset)
	if err != nil {
		t.Fatal(err)
	}
}

func TestARowThatIsOnlyHalfWrittenIsUnknown(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 60, 3)
	var versions [][]byte
	var texts []string
	for _, roundTripTime := range []float64{10, 20} {
		writeAnswers(t, store, start, roundTripTime, lost)
		changeRow(t, store, start, func(encoded []byte) { versions = append(versions, bytes.Clone(encoded)) })
		texts = append(texts, text(read(t, store, start, start.Add(minuteLength), minuteLength).Rows[0]))
	}
	unknownRows := 0
	for written := range statisticsRowBytes + 1 {
		changeRow(t, store, start, func(encoded []byte) {
			copy(encoded, versions[0])
			copy(encoded, versions[1][:written])
		})
		row := read(t, store, start, start.Add(minuteLength), minuteLength).Rows[0]
		if row.hasPings() && !slices.Contains(texts, text(row)) {
			t.Errorf("the row after %d bytes is %+v, which nobody wrote", written, row)
		}
		if !row.hasPings() {
			unknownRows++
		}
	}
	if unknownRows < 90 {
		t.Errorf("%d of the unfinished rows are unknown, want all that contain bytes of both versions", unknownRows)
	}
}

func TestARowWithAWrongByteIsUnknown(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 60, 3)
	writeAnswers(t, store, start, 10)
	for index := range statisticsRowBytes {
		changeRow(t, store, start, func(encoded []byte) { encoded[index] ^= 1 })
		if row := read(t, store, start, start.Add(minuteLength), minuteLength).Rows[0]; row.hasPings() {
			t.Errorf("the row with the wrong byte %d is %+v, want a gap", index, row)
		}
		changeRow(t, store, start, func(encoded []byte) { encoded[index] ^= 1 })
	}
	if row := read(t, store, start, start.Add(minuteLength), minuteLength).Rows[0]; !row.hasPings() {
		t.Error("the row is unknown although all bytes are right again")
	}
}

func TestTheUnfinishedRowsOfARing(t *testing.T) {
	file := NewStore(t.TempDir(), safefile.Skip).targetFile(quad9)
	createWithRings(t, file, 60, 5)
	opened, err := file.open(os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	hours := opened.hours
	startOf := func(index int) time.Time {
		return start.Add(time.Duration(index) * hourLength)
	}
	values := encodeStatistics(Row{Statistics: statisticsOf(t, 10)})
	// The place of hour 2 is empty. The place of hour 3 contains an unfinished row of an earlier hour. The row
	// of hour 4 consists only of its start time, as after a crash.
	err = errors.Join(
		hours.write(startOf(0), values),
		hours.writeUnfinished(startOf(1)),
		hours.writeUnfinished(startOf(3-5)),
		hours.writeBytes(startOf(4), encodeRow(startOf(4), values)[:startBytes]),
	)
	if err != nil {
		t.Fatal(err)
	}
	rows, readError := hours.read(startOf(0), startOf(5))
	unfinished, unfinishedError := hours.readUnfinished(startOf(0), startOf(5))
	err = errors.Join(readError, unfinishedError)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || !rows[0].startedAt.Equal(startOf(0)) {
		t.Errorf("the rows are %v, want only that of hour 0", rows)
	}
	if !slices.Equal(unfinished, []time.Time{startOf(1), startOf(4)}) {
		t.Errorf("the unfinished rows are %v, want those of the hours 1 and 4", unfinished)
	}
}

func TestAFileThatWasCutKeepsItsFirstRows(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 120, 3)
	for index := range 5 {
		writeAnswers(t, store, start.Add(minutes(index)), 10)
	}
	// Remove the last byte of the third row.
	err := os.Truncate(store.targetFile(quad9).path, offsetOfMinute(t, store, start.Add(minutes(3)))-1)
	if err != nil {
		t.Fatal(err)
	}
	if got := medians(read(t, store, start, start.Add(minutes(5)), minuteLength).Rows); !slices.Equal(got, []float64{10, 10, -1, -1, -1}) {
		t.Errorf("the medians are %v, want two rows and three gaps", got)
	}
	writeAnswers(t, store, start.Add(minutes(4)), 20)
	finishHours(t, store, start.Add(hourLength))
	if got := medians(read(t, store, start, start.Add(minutes(5)), minuteLength).Rows); !slices.Equal(got, []float64{10, 10, -1, -1, 20}) {
		t.Errorf("the medians after another minute are %v, want this minute as well", got)
	}
	if hour := read(t, store, start, start.Add(hourLength), hourLength).Rows[0]; hour.Sent != 3 {
		t.Errorf("the hour has %d pings, want 3", hour.Sent)
	}
}

func TestTheFileOfANewTargetIsMostlyAHole(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	writeAnswers(t, store, start, 10)
	writeAnswers(t, store, start.Add(minutes(30)), 20)
	finishHours(t, store, start.Add(hourLength))
	err := store.Sync()
	if err != nil {
		t.Fatal(err)
	}
	information, err := os.Stat(store.targetFile(quad9).path)
	if err != nil {
		t.Fatal(err)
	}
	usedBytes := information.Sys().(*syscall.Stat_t).Blocks * 512
	if usedBytes > 200_000 {
		t.Errorf("the file uses %d bytes of the disk for three rows", usedBytes)
	}
	rows := read(t, store, start.Add(-hourLength), start.Add(hourLength), minutes(30)).Rows
	if got := medians(rows); !slices.Equal(got, []float64{-1, -1, 10, 20}) {
		t.Errorf("the medians are %v, want a gap before the first row", got)
	}
}

func TestTheRingsReplaceTheirOldestRows(t *testing.T) {
	store := NewStore(t.TempDir(), safefile.Skip)
	createWithRings(t, store.targetFile(quad9), 100, 5)
	end := start.Add(10 * hourLength)
	for index := range 600 {
		writeAnswers(t, store, start.Add(minutes(index)), float64(index))
		finishHours(t, store, start.Add(minutes(index+1)))
	}
	var wantMinutes []float64
	for index := range 100 {
		wantMinutes = append(wantMinutes, float64(500+index))
	}
	window := Window{StartedAt: end.Add(-minutes(100)), EndedAt: end, RowLength: minuteLength}
	series, err := store.ReadTarget(quad9, window, end)
	if err != nil {
		t.Fatal(err)
	}
	if got := medians(series.Rows); !slices.Equal(got, wantMinutes) {
		t.Errorf("the medians of the last 100 minutes are %v, want 500 to 599", got)
	}
	wantHours := []float64{-1, -1, -1, -1, -1, 330, 390, 450, 510, 570}
	if got := medians(read(t, store, start, end, hourLength).Rows); !slices.Equal(got, wantHours) {
		t.Errorf("the medians of the hours are %v, want %v", got, wantHours)
	}
}
