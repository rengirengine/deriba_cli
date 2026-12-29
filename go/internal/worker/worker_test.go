package worker

import (
	"context"
	"encoding/binary"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDescribe(t *testing.T) {
	client := startServer(t)
	description := result[WorkerDescription](client, "worker.describe", map[string]any{})
	want := WorkerDescription{WorkerVersion: "1.2.3", OperatingSystem: runtime.GOOS, Architecture: runtime.GOARCH}
	if description != want {
		t.Errorf("got the description %+v, want %+v", description, want)
	}
}

func TestInvalidRequestsGetAnError(t *testing.T) {
	client := startServer(t)
	message := client.requireError(KindUnknownOperation, "sampling.nxt", map[string]any{})
	if !strings.Contains(message, `did you mean "sampling.next"`) {
		t.Errorf("got the message %q, want a suggestion", message)
	}
	message = client.requireError(KindInvalidArguments, "configuration.load", map[string]any{"configuration_paht": "/x"})
	if !strings.Contains(message, "configuration_paht") {
		t.Errorf("got the message %q, want the misspelled name", message)
	}
	client.requireError(KindInvalidArguments, "configuration.load", map[string]any{})
	client.requireError(KindConfigurationNotLoaded, "sampling.next", map[string]any{"after": nil})
	client.requireError(KindConfigurationNotLoaded, "alerts.evaluate", map[string]any{})
	client.write([]byte("{not json"))
	received := client.receive()
	if received.Error.Kind != KindMalformedRequest || received.RequestID != 0 {
		t.Errorf("got %+v after a request that is not JSON", received)
	}
	// The server must continue after these errors.
	result[WorkerDescription](client, "worker.describe", nil)
}

func TestATooLongRequestEndsTheSession(t *testing.T) {
	client := startServerWithSignal(t, context.Background(), time.Minute)
	_, err := client.requests.Write(binary.BigEndian.AppendUint32(nil, maximumMessageBytes+1))
	if err != nil {
		t.Fatal(err)
	}
	err = <-client.ended
	if err == nil || !strings.Contains(err.Error(), "the worker accepts at most") {
		t.Errorf("Serve returned the error %v", err)
	}
}

// systemd sends the signal to the daemon and the worker at the same time, so the daemon can still send
// requests afterwards.
func TestASignalEndsTheMeasurementButNotTheSession(t *testing.T) {
	signaled, sendSignal := context.WithCancel(context.Background())
	client := startServerWithSignal(t, signaled, time.Minute)
	configuration := newTestConfiguration(t)
	configuration.writeTargets(localPort(t), "Office")
	result[LoadedConfiguration](client, "configuration.load", configuration.arguments())
	sendSignal()
	deadline := time.Now().Add(10 * time.Second)
	for client.call("alerts.evaluate", nil).Error.Kind != KindWorkerStopping {
		if time.Now().After(deadline) {
			t.Fatal("the worker does not stop after the signal")
		}
	}
	client.requireError(KindWorkerStopping, "configuration.load", configuration.arguments())
	result[struct{}](client, "sampling.stop", nil)
	result[WorkerDescription](client, "worker.describe", nil)
	// The data directory must be available for another worker.
	next := startServer(t)
	result[LoadedConfiguration](next, "configuration.load", configuration.arguments())
	client.end()
}

// If the daemon is not stopping, it starts a new worker after this error.
func TestAnInputThatStaysOpenAfterASignalEndsTheSession(t *testing.T) {
	signaled, sendSignal := context.WithCancel(context.Background())
	client := startServerWithSignal(t, signaled, 20*time.Millisecond)
	sendSignal()
	err := <-client.ended
	if err == nil || !strings.Contains(err.Error(), "still open") {
		t.Errorf("Serve returned the error %v", err)
	}
}

// The client does not read the response, which blocks the request. A disk that is not responding has the same
// effect.
func TestARequestThatDoesNotEndCannotHoldTheWorker(t *testing.T) {
	client := startServerWithSignal(t, context.Background(), 20*time.Millisecond)
	client.send("worker.describe", nil)
	client.requests.Close()
	err := <-client.ended
	if err == nil || !strings.Contains(err.Error(), "did not end within") {
		t.Errorf("Serve returned the error %v", err)
	}
}

// While a configuration is applied, measurementMutex is locked.
func TestASignalWhileAConfigurationIsApplied(t *testing.T) {
	signaled, sendSignal := context.WithCancel(context.Background())
	client := startServerWithSignal(t, signaled, 20*time.Millisecond)
	client.server.measurementMutex.Lock()
	defer client.server.measurementMutex.Unlock()
	sendSignal()
	err := <-client.ended
	if err == nil || !strings.Contains(err.Error(), "still open") || !strings.Contains(err.Error(), "did not end within") {
		t.Errorf("Serve returned the error %v", err)
	}
}
