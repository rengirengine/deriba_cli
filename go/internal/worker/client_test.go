package worker

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// client sends requests to a Server and reads the responses through in-memory pipes, in place of the daemon.
type client struct {
	t         *testing.T
	server    *Server
	requests  *io.PipeWriter
	responses *io.PipeReader
	// ended receives the result of Serve.
	ended         chan error
	lastRequestID uint64
}

type response struct {
	RequestID uint64          `json:"request_id"`
	Succeeded bool            `json:"succeeded"`
	Result    json.RawMessage `json:"result"`
	Error     errorBody       `json:"error"`
}

// startServer starts a server that runs until the end of the test.
func startServer(t *testing.T) *client {
	t.Helper()
	client := startServerWithSignal(t, context.Background(), time.Minute)
	t.Cleanup(client.end)
	return client
}

// startServerWithSignal starts a server that receives a signal when the context signaled ends. patience
// replaces longestPatience.
func startServerWithSignal(t *testing.T, signaled context.Context, patience time.Duration) *client {
	t.Helper()
	serverInput, requests := io.Pipe()
	responses, serverOutput := io.Pipe()
	server := NewServer(serverInput, serverOutput, io.Discard, "1.2.3")
	server.patience = patience
	client := &client{
		t:         t,
		server:    server,
		requests:  requests,
		responses: responses,
		ended:     make(chan error, 1),
	}
	go func() {
		err := server.Serve(signaled)
		serverOutput.Close()
		client.ended <- err
	}()
	return client
}

// end closes the input of the server, waits until Serve returns and checks its error.
func (client *client) end() {
	client.t.Helper()
	client.requests.Close()
	go io.Copy(io.Discard, client.responses)
	err := <-client.ended
	client.ended <- err
	if err != nil {
		client.t.Errorf("Serve returned the error %v", err)
	}
}

// write sends a payload with its length prefix.
func (client *client) write(payload []byte) {
	client.t.Helper()
	message := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	_, err := client.requests.Write(append(message, payload...))
	if err != nil {
		client.t.Fatal(err)
	}
}

// send returns the ID of the request.
func (client *client) send(operation string, arguments any) uint64 {
	client.t.Helper()
	client.lastRequestID++
	payload, err := json.Marshal(map[string]any{
		"request_id": client.lastRequestID,
		"operation":  operation,
		"arguments":  arguments,
	})
	if err != nil {
		client.t.Fatal(err)
	}
	client.write(payload)
	return client.lastRequestID
}

func (client *client) receive() response {
	client.t.Helper()
	var length [lengthPrefixBytes]byte
	_, err := io.ReadFull(client.responses, length[:])
	if err != nil {
		client.t.Fatalf("reading the length of a response: %v", err)
	}
	payload := make([]byte, binary.BigEndian.Uint32(length[:]))
	_, err = io.ReadFull(client.responses, payload)
	if err != nil {
		client.t.Fatalf("reading a response: %v", err)
	}
	var received response
	err = json.Unmarshal(payload, &received)
	if err != nil {
		client.t.Fatalf("the response %s is not JSON: %v", payload, err)
	}
	return received
}

// call sends a request and waits for its response.
func (client *client) call(operation string, arguments any) response {
	client.t.Helper()
	requestID := client.send(operation, arguments)
	received := client.receive()
	if received.RequestID != requestID {
		client.t.Fatalf("got the response to the request %d, want %d", received.RequestID, requestID)
	}
	return received
}

// result returns the decoded result of a request that must succeed.
func result[Result any](client *client, operation string, arguments any) Result {
	client.t.Helper()
	received := client.call(operation, arguments)
	if !received.Succeeded {
		client.t.Fatalf("%s failed: %s: %s", operation, received.Error.Kind, received.Error.Message)
	}
	var decoded Result
	err := json.Unmarshal(received.Result, &decoded)
	if err != nil {
		client.t.Fatalf("the result of %s is %s: %v", operation, received.Result, err)
	}
	return decoded
}

// requireError sends a request that must fail with an error of this kind, and returns the message.
func (client *client) requireError(kind ErrorKind, operation string, arguments any) string {
	client.t.Helper()
	received := client.call(operation, arguments)
	if received.Succeeded || received.Result != nil {
		client.t.Fatalf("%s returned %s, want an error of the kind %s", operation, received.Result, kind)
	}
	if received.Error.Kind != kind {
		client.t.Fatalf("%s failed with %s: %s, want the kind %s", operation, received.Error.Kind, received.Error.Message, kind)
	}
	return received.Error.Message
}

// localPort returns the port of a TCP server that accepts connections.
func localPort(t *testing.T) int {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			connection.Close()
		}
	}()
	return listener.Addr().(*net.TCPAddr).Port
}

// testConfiguration is a configuration file in a temporary directory.
type testConfiguration struct {
	t             *testing.T
	path          string
	dataDirectory string
}

func newTestConfiguration(t *testing.T) *testConfiguration {
	t.Helper()
	directory := t.TempDir()
	return &testConfiguration{
		t:             t,
		path:          filepath.Join(directory, "config"),
		dataDirectory: filepath.Join(directory, "data"),
	}
}

// write writes a configuration with the data directory and these sections.
func (configuration *testConfiguration) write(sections string) {
	configuration.t.Helper()
	content := fmt.Sprintf("*** General ***\ndatadir = %s\n%s", configuration.dataDirectory, sections)
	err := os.WriteFile(configuration.path, []byte(content), 0o644)
	if err != nil {
		configuration.t.Fatal(err)
	}
}

// writeTargets writes a configuration whose targets are measured by connecting to a local port.
func (configuration *testConfiguration) writeTargets(port int, targets ...string) {
	configuration.t.Helper()
	sections := fmt.Sprintf("*** Targets ***\nprobe = TCPPing\nport = %d\n", port)
	for _, target := range targets {
		sections += fmt.Sprintf("+ %s\nhost = 127.0.0.1\n", target)
	}
	configuration.write(sections)
}

func (configuration *testConfiguration) arguments() map[string]any {
	return map[string]any{"configuration_path": configuration.path, "default_data_directory": "/not/used"}
}
