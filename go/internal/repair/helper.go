package repair

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"sync"
	"time"
)

// The helper is Deriba running as root. A request contains only the name of a repair, never a command, an
// address or a previous setting. The helper reads the state of the computer and the company rules itself. It
// stores the previous settings in a directory that only root can change.

// HelperSocket is in a directory in which only root can create files.
const HelperSocket = "/var/run/deriba-helper.sock"

const HelperDirectory = "/Library/Application Support/Deriba/repairs"

// helperRequest is the single line that a client sends.
type helperRequest struct {
	Kind     string `json:"request"`
	Repair   ID     `json:"repair,omitempty"`
	Origin   Origin `json:"origin,omitempty"`
	RecordID string `json:"record_id,omitempty"`
}

const (
	requestRepair  = "repair"
	requestUndo    = "undo"
	requestRecords = "records"
)

// helperAnswer is one line of the response. IsLast is true in the last line.
type helperAnswer struct {
	Record  *Record `json:"record,omitempty"`
	IsLast  bool    `json:"is_last"`
	Error   string  `json:"error,omitempty"`
	Message string  `json:"message,omitempty"`
}

// ErrTooMany is returned after mostRepairsPerHour or MostAlonePerDay repairs.
var ErrTooMany = fmt.Errorf("the helper has reached its limit of %d repairs in an hour or %d automatic repairs in 24 hours. Try again later",
	mostRepairsPerHour, MostAlonePerDay)

// ErrForbidden is returned if the rules of the company or of an administrator do not allow the repair.
var ErrForbidden = errors.New("the rules for this Mac do not allow this repair")

// errorsOfHelper maps error codes in the response to errors, so that the client can compare them with
// errors.Is.
var errorsOfHelper = map[string]error{
	"busy":            ErrBusy,
	"not_needed":      ErrNotNeeded,
	"permission":      ErrPermission,
	"unknown":         ErrUnknown,
	"of_company":      ErrOfCompany,
	"nothing_to_undo": ErrNothingToUndo,
	"too_many":        ErrTooMany,
	"forbidden":       ErrForbidden,
}

// Helper processes the requests of the users of this computer.
type Helper struct {
	Engine *Engine
	// CompanyRules returns the current settings from the configuration profile.
	CompanyRules func(ctx context.Context) CompanyRules
	MayAsk       func(userID uint32) bool
	// PeerOf returns the user ID of the process at the other end of a connection.
	PeerOf func(connection *net.UnixConn) (uint32, error)
	Log    func(format string, values ...any)

	mutex       sync.Mutex
	hourOfLines time.Time
	linesOfHour int
}

const (
	mostRepairsPerHour = 10
	// MostAlonePerDay is the maximum number of automatic repairs in 24 hours. A computer that needs more has a
	// problem that these repairs do not solve.
	MostAlonePerDay = 3
	// longestRequestBytes and requestTime protect the helper from faulty clients.
	longestRequestBytes = 1024
	requestTime         = 5 * time.Second
	// mostConnections and mostLinesPerHour protect the helper from clients that send requests continuously.
	mostConnections  = 32
	mostLinesPerHour = 200
)

// ErrOfUser is returned for a repair that does not require root, such as opening a page. It must run in the
// login session of the user.
var ErrOfUser = errors.New("the helper makes only the repairs that require administrator rights")

// Serve processes requests until the context is canceled. It also undoes interrupted repairs.
func (helper *Helper) Serve(ctx context.Context, listener *net.UnixListener) error {
	var group sync.WaitGroup
	defer group.Wait()
	// After an error, this cancels the other goroutines before group.Wait.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	defer func() {
		stop()
		// Close removes the file of the socket. Without this call, the function above could remove it later, when
		// the next helper already uses the path. A second call waits until the first one has removed the file.
		_ = listener.Close()
	}()
	places := make(chan struct{}, mostConnections)
	group.Go(func() { helper.tendAlways(ctx) })
	for {
		connection, err := listener.AcceptUnix()
		if ctx.Err() != nil {
			if err == nil {
				_ = connection.Close()
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("the helper cannot receive requests: %w", err)
		}
		select {
		case places <- struct{}{}:
			group.Go(func() {
				defer func() { <-places }()
				helper.answer(ctx, connection)
			})
		default:
			_ = connection.Close()
		}
	}
}

const TimeBetweenTends = 10 * time.Second

func (helper *Helper) tendAlways(ctx context.Context) {
	for {
		err := helper.Engine.Tend(ctx, func(record Record) { helper.note("%s: %s %s", record.ID, record.State, record.Reason) })
		if err != nil {
			helper.note("%v", err)
		}
		if pause(ctx, TimeBetweenTends) != nil {
			return
		}
	}
}

// note writes a line to the log. The number of lines per hour is limited, because a client could otherwise
// fill the disk.
func (helper *Helper) note(format string, values ...any) {
	helper.mutex.Lock()
	hour := time.Now().Truncate(time.Hour)
	if hour != helper.hourOfLines {
		helper.hourOfLines, helper.linesOfHour = hour, 0
	}
	helper.linesOfHour++
	count := helper.linesOfHour
	helper.mutex.Unlock()
	switch {
	case count < mostLinesPerHour:
		helper.Log(format, values...)
	case count == mostLinesPerHour:
		helper.Log("the helper writes at most %d messages per hour and omits all further messages until the next hour", mostLinesPerHour)
	}
}

func (helper *Helper) answer(ctx context.Context, connection *net.UnixConn) {
	defer connection.Close()
	encoder := json.NewEncoder(connection)
	send := func(answer helperAnswer) {
		// The errors are ignored, because the undo must continue after the client has disconnected. The deadline
		// prevents a client that does not read from blocking the helper.
		_ = connection.SetWriteDeadline(time.Now().Add(requestTime))
		_ = encoder.Encode(answer)
	}
	report := func(record Record) { send(helperAnswer{Record: &record}) }
	err := helper.perform(ctx, connection, report)
	if errors.Is(err, errNoRequest) {
		return
	}
	last := helperAnswer{IsLast: true}
	if err != nil {
		last.Message = oneLine(err)
		for name, known := range errorsOfHelper {
			if errors.Is(err, known) {
				last.Error = name
			}
		}
		helper.note("the helper did not fulfill the request: %s", last.Message)
	}
	send(last)
}

func (helper *Helper) perform(ctx context.Context, connection *net.UnixConn, report func(Record)) error {
	userID, err := helper.PeerOf(connection)
	if err != nil {
		return fmt.Errorf("the helper cannot determine which user sent the request: %w", err)
	}
	if !helper.MayAsk(userID) {
		return fmt.Errorf("the helper accepts requests only from administrators and from the user at the screen of this Mac, but not from the user %d", userID)
	}
	request, err := readRequest(connection)
	if err != nil {
		return err
	}
	switch request.Kind {
	case requestRecords:
		records, err := helper.Engine.Records()
		for _, record := range records {
			report(record)
		}
		return err
	case requestUndo:
		helper.note("the user %d requested to undo a repair", userID)
		_, err = helper.Engine.Undo(ctx, request.RecordID, report)
		return err
	case requestRepair:
		err = helper.checkRules(ctx, request)
		if err != nil {
			return err
		}
		helper.note("the user %d requested the repair %s (origin: %s)", userID, request.Repair, request.Origin)
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		err = connection.SetReadDeadline(time.Time{})
		if err != nil {
			return err
		}
		go endWithClient(connection, cancel)
		_, err = helper.Engine.Perform(ctx, request.Repair, request.Origin, report)
		return err
	}
	return fmt.Errorf("the helper does not know the request %q", request.Kind)
}

// endWithClient cancels a repair when its client disconnects, so that the previous settings are restored. It
// returns when the connection is closed.
func endWithClient(connection *net.UnixConn, cancel context.CancelFunc) {
	// Clients send no data after the request. The limit applies to faulty clients.
	_, _ = io.Copy(io.Discard, io.LimitReader(connection, longestRequestBytes))
	cancel()
}

// errNoRequest is returned if a client disconnects without a request, as IsRunning does.
var errNoRequest = errors.New("the request is empty")

func readRequest(connection *net.UnixConn) (helperRequest, error) {
	err := connection.SetReadDeadline(time.Now().Add(requestTime))
	if err != nil {
		return helperRequest{}, err
	}
	reader := bufio.NewReaderSize(connection, longestRequestBytes)
	line, err := reader.ReadSlice('\n')
	if errors.Is(err, io.EOF) && len(line) == 0 {
		return helperRequest{}, errNoRequest
	}
	if err != nil {
		return helperRequest{}, fmt.Errorf("the helper cannot read the request: %w", err)
	}
	var request helperRequest
	err = json.Unmarshal(line, &request)
	if err != nil {
		return helperRequest{}, fmt.Errorf("the helper cannot read the request: %w", err)
	}
	return request, nil
}

// checkRules enforces the limits that a client cannot change.
func (helper *Helper) checkRules(ctx context.Context, request helperRequest) error {
	repair, isKnown := Find(request.Repair)
	if !isKnown {
		return ErrUnknown
	}
	if repair.Needs <= PermissionOfEveryone {
		return ErrOfUser
	}
	if !slices.Contains([]Origin{OriginAsked, OriginAlone, OriginCompany}, request.Origin) {
		return fmt.Errorf("the helper does not know the origin %q", request.Origin)
	}
	rules := Rules{company: helper.CompanyRules(ctx)}
	mayRunAlone := repair.MayRunAlone && rules.company.Level == LevelAlone && !rules.IsPaused(helper.Engine.Now())
	if !rules.Offers(repair.ID) || request.Origin == OriginAlone && !mayRunAlone {
		return ErrForbidden
	}
	records, err := helper.Engine.Records()
	if err != nil {
		return err
	}
	now := helper.Engine.Now()
	if countSince(records, now.Add(-time.Hour), OriginAsked, OriginAlone, OriginCompany) >= mostRepairsPerHour {
		return ErrTooMany
	}
	if request.Origin == OriginAlone && CountAlone(records, now) >= MostAlonePerDay {
		return ErrTooMany
	}
	return nil
}

// CountAlone returns the number of automatic repairs in the last 24 hours.
func CountAlone(records []Record, now time.Time) int {
	return countSince(records, now.Add(-24*time.Hour), OriginAlone)
}

func countSince(records []Record, start time.Time, origins ...Origin) int {
	count := 0
	for _, record := range records {
		if record.StartedUnixSeconds >= start.Unix() && slices.Contains(origins, record.Origin) {
			count++
		}
	}
	return count
}

type HelperClient struct{ SocketPath string }

// connectTime allows launchd to start the helper.
const connectTime = 2 * time.Second

// IsRunning returns true if the helper is installed and accepts connections.
func (client *HelperClient) IsRunning() bool {
	connection, err := client.connect()
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

func (client *HelperClient) connect() (net.Conn, error) {
	return net.DialTimeout("unix", client.SocketPath, connectTime)
}

// longestRepairTime is longer than a repair, its check and its undo together.
const longestRepairTime = 3 * time.Minute

// send returns the last record of the response. If the context is canceled, the helper restores the previous
// settings, and send waits until this is complete.
func (client *HelperClient) send(ctx context.Context, request helperRequest, report func(Record)) (Record, error) {
	connection, err := client.connect()
	if err != nil {
		return Record{}, fmt.Errorf("Deriba cannot connect to its helper: %w", err)
	}
	defer connection.Close()
	err = connection.SetDeadline(time.Now().Add(longestRepairTime))
	if err != nil {
		return Record{}, err
	}
	err = json.NewEncoder(connection).Encode(request)
	if err != nil {
		return Record{}, fmt.Errorf("Deriba cannot send the request to its helper: %w", err)
	}
	stop := context.AfterFunc(ctx, func() {
		if writer, canClose := connection.(interface{ CloseWrite() error }); canClose {
			_ = writer.CloseWrite()
		}
	})
	defer stop()
	var last Record
	decoder := json.NewDecoder(connection)
	for {
		var answer helperAnswer
		err = decoder.Decode(&answer)
		if err != nil {
			return last, fmt.Errorf("Deriba did not receive the complete response of its helper: %w", err)
		}
		if answer.Record != nil {
			last = *answer.Record
			report(last)
		}
		if answer.IsLast {
			return last, answer.err()
		}
	}
}

func (answer helperAnswer) err() error {
	if known, isKnown := errorsOfHelper[answer.Error]; isKnown {
		return known
	}
	if answer.Message != "" {
		return errors.New(answer.Message)
	}
	return nil
}

// ListenAsHelper makes the socket writable for all users. MayAsk checks the user of each connection.
func ListenAsHelper(path string) (*net.UnixListener, error) {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	err = os.Chmod(path, 0o666)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	return listener, nil
}
