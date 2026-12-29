// Package worker implements `deriba worker`, the child process that the C# daemon deribad uses for
// measurements and for reading and writing data.
//
// The worker reads requests from stdin and writes responses to stdout and log messages to stderr. Each
// message consists of a 4-byte big-endian length and UTF-8 JSON of that length. Requests run concurrently, so
// responses can arrive in any order. Each response contains the request_id of its request. The protocol is
// specified in wiki/developers/protocol.md.
package worker

// This file contains the transport. The operations are in operations.go, and their result types are in
// results.go.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"deriba/internal/config"
	"deriba/internal/suggest"
)

const (
	// maximumMessageBytes limits the size of requests. The size of responses is not limited.
	maximumMessageBytes = 64 << 20
	// lengthPrefixBytes is the size of the length before each message.
	lengthPrefixBytes = 4
)

// ErrorKind is the machine-readable kind of an error. The error also contains a message for users.
type ErrorKind string

const (
	KindMalformedRequest       ErrorKind = "malformed_request"
	KindUnknownOperation       ErrorKind = "unknown_operation"
	KindInvalidArguments       ErrorKind = "invalid_arguments"
	KindConfigurationNotLoaded ErrorKind = "configuration_not_loaded"
	KindConfigurationInvalid   ErrorKind = "configuration_invalid"
	KindDataDirectoryLocked    ErrorKind = "data_directory_locked"
	KindDataDirectoryChanged   ErrorKind = "data_directory_changed"
	KindDataDirectoryFailed    ErrorKind = "data_directory_failed"
	KindWorkerStopping         ErrorKind = "worker_stopping"
	KindInternalError          ErrorKind = "internal_error"
)

// longestPatience is the maximum time from a signal to the end of the input, and from the end of the input to
// the end of the measurement and the running requests. When the daemon stops, it closes the input much
// earlier.
const longestPatience = 10 * time.Second

// Server serves one pair of input and output streams, usually stdin and stdout.
type Server struct {
	input   io.Reader
	output  io.Writer
	log     io.Writer
	version string
	// HelperProgram is the program that reads the Wi-Fi connection and the power state of a Mac (see
	// link.ReadComputer). If it is empty, both remain unknown. Set it before Serve.
	HelperProgram string
	// DescribePlace returns a sentence about the cause of the current problem, or an empty string if there is no
	// problem or the cause is unknown. It is a field because its implementation is in the package of the
	// commands, which `deriba diagnose` also uses. Set it before Serve.
	DescribePlace func(configuration *config.Configuration) (string, error)

	// writeMutex prevents concurrent requests from interleaving their responses.
	writeMutex sync.Mutex
	// measurementMutex protects the next two fields. It is locked while a configuration is applied. measurement
	// is nil if the worker is not measuring. isStopping is true after a signal.
	measurementMutex sync.Mutex
	measurement      *measurement
	isStopping       bool
	// patience is longestPatience, except in tests.
	patience time.Duration
	// running counts the running requests. Serve waits for them before it returns.
	running sync.WaitGroup
	// stopError is the error that occurred when the measurement ended after a signal. Read it only after
	// running.Wait.
	stopError error
}

// NewServer creates a server. version is returned by worker.describe.
func NewServer(input io.Reader, output io.Writer, log io.Writer, version string) *Server {
	server := &Server{
		input:    input,
		output:   output,
		log:      log,
		version:  version,
		patience: longestPatience,
	}
	return server
}

type requestEnvelope struct {
	RequestID uint64          `json:"request_id"`
	Operation string          `json:"operation"`
	Arguments json.RawMessage `json:"arguments"`
}

type errorBody struct {
	Kind    ErrorKind `json:"kind"`
	Message string    `json:"message"`
}

// responseEnvelope contains Result if the request succeeded, and Error otherwise.
type responseEnvelope struct {
	RequestID uint64     `json:"request_id"`
	Succeeded bool       `json:"succeeded"`
	Result    any        `json:"result,omitempty"`
	Error     *errorBody `json:"error,omitempty"`
}

type operationError struct {
	kind    ErrorKind
	message string
}

func newOperationError(kind ErrorKind, format string, arguments ...any) *operationError {
	return &operationError{kind: kind, message: fmt.Sprintf(format, arguments...)}
}

// errInputEnded means that the input ended between two requests, which is the normal end of a session.
var errInputEnded = errors.New("the input ended")

// Serve responds to requests until the input ends. It returns an error after a request with invalid framing,
// because the position of the next request is unknown. Before it returns, it completes the running requests
// and ends the measurement.
//
// The context signaled ends when the process receives a signal such as SIGTERM. The worker then ends the
// measurement immediately, but continues to respond to requests, because systemd sends the signal to the
// daemon and the worker at the same time. If the input does not end soon after the signal, Serve returns an
// error. A daemon that is still running then starts a new worker.
//
// Serve waits for the requests and the measurement only for a limited time, because a disk that is not
// responding could block them forever. The worker would then outlive the daemon.
func (server *Server) Serve(signaled context.Context) error {
	ctx, endRequests := context.WithCancel(context.Background())
	defer endRequests()
	inputs := make(chan input)
	go server.readInputs(ctx, inputs)
	err := server.serveInputs(ctx, signaled, inputs)
	endRequests()
	ended := make(chan error, 1)
	go func() {
		server.running.Wait()
		ended <- errors.Join(server.stopError, server.stopMeasuring())
	}()
	select {
	case stopError := <-ended:
		return errors.Join(err, stopError)
	case <-time.After(server.patience):
		return errors.Join(err, fmt.Errorf("the requests and the measurement did not end within %v s", server.patience.Seconds()))
	}
}

// input is the payload of a request, or the error that ended the input.
type input struct {
	payload []byte
	err     error
}

// readInputs runs in a separate goroutine, because ctx cannot interrupt a blocked read.
func (server *Server) readInputs(ctx context.Context, inputs chan<- input) {
	reader := bufio.NewReader(server.input)
	for {
		payload, err := readRequestPayload(reader)
		select {
		case inputs <- input{payload: payload, err: err}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// serveInputs starts an operation for each request, until the input ends or patience has elapsed after a
// signal.
func (server *Server) serveInputs(ctx context.Context, signaled context.Context, inputs <-chan input) error {
	signal := signaled.Done()
	var patienceEnded <-chan time.Time
	for {
		select {
		case next := <-inputs:
			if errors.Is(next.err, errInputEnded) {
				return nil
			}
			if next.err != nil {
				return next.err
			}
			server.startOperation(ctx, next.payload)
		case <-signal:
			signal = nil
			server.running.Go(func() {
				server.stopError = server.stopForever()
			})
			patienceEnded = time.After(server.patience)
		case <-patienceEnded:
			return fmt.Errorf("the standard input was still open %v s after the signal to stop", server.patience.Seconds())
		}
	}
}

func (server *Server) startOperation(ctx context.Context, payload []byte) {
	var request requestEnvelope
	err := json.Unmarshal(payload, &request)
	if err != nil || request.Operation == "" {
		server.respondToMalformedRequest(request.RequestID, err)
		return
	}
	server.running.Go(func() {
		server.handle(ctx, request)
	})
}

// readRequestPayload returns errInputEnded if the input ends before the length of the next request.
func readRequestPayload(reader io.Reader) ([]byte, error) {
	var lengthPrefix [lengthPrefixBytes]byte
	_, err := io.ReadFull(reader, lengthPrefix[:])
	if errors.Is(err, io.EOF) {
		return nil, errInputEnded
	}
	if err != nil {
		return nil, fmt.Errorf("cannot read the length of a request: %w", err)
	}
	payloadBytes := binary.BigEndian.Uint32(lengthPrefix[:])
	if payloadBytes > maximumMessageBytes {
		return nil, fmt.Errorf("a request has %d bytes, although the worker accepts at most %d bytes", payloadBytes, maximumMessageBytes)
	}
	payload := make([]byte, payloadBytes)
	_, err = io.ReadFull(reader, payload)
	if err != nil {
		return nil, fmt.Errorf("cannot read a request of %d bytes: %w", payloadBytes, err)
	}
	return payload, nil
}

// respondToMalformedRequest uses the request ID 0 if the ID could not be decoded.
func (server *Server) respondToMalformedRequest(requestID uint64, decodeError error) {
	reason := "the field operation is missing"
	if decodeError != nil {
		reason = decodeError.Error()
	}
	message := `the request does not have the form {"request_id":N,"operation":"...","arguments":{...}}: ` + reason
	server.respondWithError(requestID, KindMalformedRequest, message)
}

func (server *Server) respondWithError(requestID uint64, kind ErrorKind, message string) {
	response := responseEnvelope{
		RequestID: requestID,
		Error:     &errorBody{Kind: kind, Message: message},
	}
	server.respond(response)
}

// respond writes the length and the payload in a single call of Write.
func (server *Server) respond(response responseEnvelope) {
	payload, err := json.Marshal(response)
	if err != nil {
		encodingFailure := responseEnvelope{
			RequestID: response.RequestID,
			Error:     &errorBody{Kind: KindInternalError, Message: "cannot encode the result as JSON: " + err.Error()},
		}
		// Ignore the error, because a value that contains only a number, a boolean and strings can always be
		// encoded.
		payload, _ = json.Marshal(encodingFailure)
	}
	var lengthPrefix [lengthPrefixBytes]byte
	binary.BigEndian.PutUint32(lengthPrefix[:], uint32(len(payload)))
	server.writeMutex.Lock()
	defer server.writeMutex.Unlock()
	_, err = server.output.Write(append(lengthPrefix[:], payload...))
	if err != nil {
		fmt.Fprintf(server.log, "deriba worker: cannot write the response to the request %d: %v\n", response.RequestID, err)
	}
}

// handle runs the operation of a request and sends the response.
func (server *Server) handle(ctx context.Context, request requestEnvelope) {
	defer server.recoverFromCrash(request)
	requested, isKnown := findOperation(request.Operation)
	if !isKnown {
		names := operationNames()
		message := fmt.Sprintf("unknown operation %q%s. The available operations are %s",
			request.Operation, suggest.DidYouMean(request.Operation, names), strings.Join(names, ", "))
		server.respondWithError(request.RequestID, KindUnknownOperation, message)
		return
	}
	result, failure := requested.run(ctx, server, request.Arguments)
	if failure != nil {
		server.respondWithError(request.RequestID, failure.kind, failure.message)
		return
	}
	server.respond(responseEnvelope{RequestID: request.RequestID, Succeeded: true, Result: result})
}

// recoverFromCrash must be deferred. If the operation panics, it responds with an internal error, so that the
// session continues.
func (server *Server) recoverFromCrash(request requestEnvelope) {
	recovered := recover()
	if recovered == nil {
		return
	}
	message := fmt.Sprintf("the operation %s ended because of an internal error: %v", request.Operation, recovered)
	server.respondWithError(request.RequestID, KindInternalError, message)
}

// decodeArguments decodes the arguments into the value that into points to. It returns an error for unknown
// fields, in order to report misspelled names. Missing arguments and null are treated as {}.
func decodeArguments(rawArguments json.RawMessage, into any) *operationError {
	trimmedArguments := bytes.TrimSpace(rawArguments)
	if len(trimmedArguments) == 0 || string(trimmedArguments) == "null" {
		rawArguments = []byte("{}")
	}
	decoder := json.NewDecoder(bytes.NewReader(rawArguments))
	decoder.DisallowUnknownFields()
	err := decoder.Decode(into)
	if err != nil {
		return newOperationError(KindInvalidArguments, "the arguments of the request are not valid: %v", err)
	}
	return nil
}
