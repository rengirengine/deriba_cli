package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/minute"
	"deriba/internal/worker"
)

// programVariable is an environment variable. If it is set, this test program runs Deriba instead of the
// tests.
const programVariable = "DERIBA_TEST_IS_PROGRAM"

// TestMain allows tests to start Deriba as a separate process without building it. It sets the time zone to
// UTC so that the commands print the same times on every computer.
func TestMain(m *testing.M) {
	if os.Getenv(programVariable) != "" {
		main()
		return
	}
	time.Local = time.UTC
	// The tests must not send DNS queries for the addresses of routers.
	lookupRouterName = func(_ context.Context, address string) ([]string, error) {
		return nil, &net.DNSError{Err: "no such host", Name: address, IsNotFound: true}
	}
	// startTending starts the current executable, which is the test program here. It would run all tests again.
	startTending = func(*invocation) error { return errors.New("a test must not start a process") }
	os.Exit(m.Run())
}

// workerProcess is a `deriba worker` in a separate process. One of its minutes lasts for a second.
type workerProcess struct {
	t             *testing.T
	command       *exec.Cmd
	requests      io.WriteCloser
	responses     io.ReadCloser
	lastRequestID int
}

func startWorkerProcess(t *testing.T) *workerProcess {
	t.Helper()
	command := exec.Command(os.Args[0], "worker")
	command.Env = []string{programVariable + "=1", minute.LengthVariable + "=1", "HOME=" + t.TempDir()}
	command.Stderr = os.Stderr
	requests, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	responses, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	err = command.Start()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { command.Process.Kill() })
	return &workerProcess{
		t:         t,
		command:   command,
		requests:  requests,
		responses: responses,
	}
}

func (process *workerProcess) send(operation string, arguments map[string]any) {
	process.t.Helper()
	process.lastRequestID++
	payload, err := json.Marshal(map[string]any{
		"request_id": process.lastRequestID,
		"operation":  operation,
		"arguments":  arguments,
	})
	if err != nil {
		process.t.Fatal(err)
	}
	_, err = process.requests.Write(append(binary.BigEndian.AppendUint32(nil, uint32(len(payload))), payload...))
	if err != nil {
		process.t.Fatal(err)
	}
}

// call sends a request and decodes its result. It skips the responses to earlier requests.
func (process *workerProcess) call(operation string, arguments map[string]any, result any) {
	process.t.Helper()
	process.send(operation, arguments)
	for {
		var length [4]byte
		_, err := io.ReadFull(process.responses, length[:])
		if err != nil {
			process.t.Fatalf("reading the response to %s: %v", operation, err)
		}
		payload := make([]byte, binary.BigEndian.Uint32(length[:]))
		_, err = io.ReadFull(process.responses, payload)
		if err != nil {
			process.t.Fatal(err)
		}
		var response struct {
			RequestID int             `json:"request_id"`
			Succeeded bool            `json:"succeeded"`
			Result    json.RawMessage `json:"result"`
		}
		err = json.Unmarshal(payload, &response)
		if err != nil {
			process.t.Fatal(err)
		}
		if response.RequestID != process.lastRequestID {
			continue
		}
		if !response.Succeeded {
			process.t.Fatalf("%s returned %s", operation, payload)
		}
		err = json.Unmarshal(response.Result, result)
		if err != nil {
			process.t.Fatal(err)
		}
		return
	}
}

// endBySignal sends a signal to the worker and then stops it like a daemon that received the same signal.
func (process *workerProcess) endBySignal(signal os.Signal) {
	process.t.Helper()
	err := process.command.Process.Signal(signal)
	if err != nil {
		process.t.Fatal(err)
	}
	process.call("sampling.stop", nil, &struct{}{})
	process.requests.Close()
}

// waitForMinute reads the records that follow the given number until it finds a minute with a response. It
// returns the number of this record.
func (process *workerProcess) waitForMinute(after *int64) int64 {
	process.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		var answer worker.NextRecords
		process.call("sampling.next", map[string]any{"after": after}, &answer)
		if answer.Problem != nil {
			process.t.Fatalf("the worker reports the problem %q", *answer.Problem)
		}
		for _, text := range answer.Records {
			var record struct {
				RecordNumber int64  `json:"record_number"`
				Kind         string `json:"kind"`
				Targets      []struct {
					Sent int `json:"sent"`
					Lost int `json:"lost"`
				} `json:"targets"`
			}
			err := json.Unmarshal(text, &record)
			if err != nil {
				process.t.Fatal(err)
			}
			after = &record.RecordNumber
			if record.Kind == "minute" && record.Targets[0].Sent > record.Targets[0].Lost {
				return *after
			}
		}
	}
	process.t.Fatal("the worker does not record a minute with an answer")
	return 0
}

// requireEnd checks that the process ends without an error.
func (process *workerProcess) requireEnd() {
	process.t.Helper()
	ended := make(chan error, 1)
	go func() { ended <- process.command.Wait() }()
	select {
	case err := <-ended:
		if err != nil {
			process.t.Errorf("the worker ended with %v", err)
		}
	case <-time.After(10 * time.Second):
		process.t.Error("the worker does not end")
	}
}

// writeWorkerConfiguration writes a configuration with two targets. The first one responds. The second one is
// a web page that never loads, so a ping is always pending when the worker ends.
func writeWorkerConfiguration(t *testing.T) (string, string) {
	t.Helper()
	silentServer := &http.Server{
		Handler: http.HandlerFunc(func(_ http.ResponseWriter, request *http.Request) {
			<-request.Context().Done()
		}),
		ReadHeaderTimeout: time.Minute,
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go silentServer.Serve(listener)
	t.Cleanup(func() { silentServer.Close() })
	directory := t.TempDir()
	dataDirectory := filepath.Join(directory, "data")
	path := filepath.Join(directory, "config")
	content := fmt.Sprintf(`*** General ***
datadir = %s

*** Targets ***
probe = TCPPing
interval = 1
port = %d
+ Computer
host = 127.0.0.1
+ Page
probe = Curl
timeout = 2
urlformat = http://%%host%%/
host = %s
`, dataDirectory, localTCPListener(t), listener.Addr())
	err = os.WriteFile(path, []byte(content), 0o644)
	if err != nil {
		t.Fatal(err)
	}
	return path, dataDirectory
}

// readPingLog returns the content of all files of the ping log.
func readPingLog(t *testing.T, dataDirectory string) string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dataDirectory, "pings", "0*.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	for _, path := range paths {
		content, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		log.Write(content)
	}
	return log.String()
}

// The worker must save its latest results regardless of how it ends. The log then shows that the measurement
// stopped while the ping to the web page was pending. As in normal operation, a request for the next records
// is open at this time.
func TestAWorkerThatEndsSavesItsResults(t *testing.T) {
	for _, test := range []struct {
		what string
		end  func(process *workerProcess)
	}{
		{"the end of the input", func(process *workerProcess) { process.requests.Close() }},
		{"the death of the recorder", func(process *workerProcess) {
			process.responses.Close()
			process.requests.Close()
		}},
		{"SIGTERM", func(process *workerProcess) { process.endBySignal(syscall.SIGTERM) }},
		{"SIGINT", func(process *workerProcess) { process.endBySignal(syscall.SIGINT) }},
	} {
		t.Run(test.what, func(t *testing.T) {
			t.Parallel()
			path, dataDirectory := writeWorkerConfiguration(t)
			process := startWorkerProcess(t)
			process.call("configuration.load", map[string]any{"configuration_path": path}, &worker.LoadedConfiguration{})
			number := process.waitForMinute(nil)
			process.send("sampling.next", map[string]any{"after": number})
			test.end(process)
			process.requireEnd()
			log := readPingLog(t, dataDirectory)
			if !strings.Contains(log, `"reason":"stopped"`) {
				t.Errorf("the log does not contain the end of the measurement:\n%s", log)
			}
		})
	}
}

// After a crash of the worker, the daemon requests the records that follow the last one it received. The new
// worker must continue the numbers.
func TestTheRecordsContinueAfterACrash(t *testing.T) {
	path, _ := writeWorkerConfiguration(t)
	arguments := map[string]any{"configuration_path": path}
	first := startWorkerProcess(t)
	first.call("configuration.load", arguments, &worker.LoadedConfiguration{})
	number := first.waitForMinute(nil)
	err := first.command.Process.Kill()
	if err != nil {
		t.Fatal(err)
	}
	second := startWorkerProcess(t)
	second.call("configuration.load", arguments, &worker.LoadedConfiguration{})
	nextNumber := second.waitForMinute(&number)
	if nextNumber <= number {
		t.Errorf("the next minute has the number %d after %d", nextNumber, number)
	}
}
