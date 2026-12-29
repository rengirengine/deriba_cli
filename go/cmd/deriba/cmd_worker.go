package main

import (
	"context"
	"fmt"
	"os/signal"
	"runtime"
	"syscall"
	"time"

	"deriba/internal/config"
	"deriba/internal/worker"
)

const workerUsage = `usage: deriba worker

The recorder starts this command itself and uses it for all measurements. Run
deriba worker only if you want to debug the protocol between the two programs.

deriba worker reads requests from the standard input and writes the responses to
the standard output. Every message begins with its length as a 4-byte big-endian
number, followed by the request or the response as JSON. All operations are
described in wiki/developers/protocol.md in the source code.`

const versionUsage = `usage: deriba version

Print the version of Deriba, the operating system, the processor architecture
and the version of Go with which Deriba was compiled.`

func runWorker(invocation *invocation, arguments []string) int {
	if len(arguments) > 0 {
		return printUsageProblem(invocation, workerUsage, newUsageProblem("worker does not take arguments"))
	}
	// If the daemon was killed, the next write to stdout causes SIGPIPE. This signal must not end the worker
	// before it has saved its results.
	signal.Ignore(syscall.SIGPIPE)
	signaled, stopListening := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopListening()
	// A second signal ends the worker immediately.
	context.AfterFunc(signaled, stopListening)
	server := worker.NewServer(invocation.stdin, invocation.stdout, invocation.stderr, version)
	server.HelperProgram = invocation.paths.WiFiProgram.Path
	server.DescribePlace = func(configuration *config.Configuration) (string, error) {
		return describePlace(invocation, configuration)
	}
	err := server.Serve(signaled)
	if err != nil {
		return printFailure(invocation, "the worker stopped with an error: %v", err)
	}
	return exitSuccess
}

// describePlace returns the location of the current problem, as in `deriba diagnose`.
func describePlace(invocation *invocation, configuration *config.Configuration) (string, error) {
	now := time.Now()
	document, err := diagnose(invocation, configuration, timeWindow{start: now.Add(-diagnosedTime), end: now})
	return document.Place(), err
}

func runVersion(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("version"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, versionUsage, problem)
	}
	fmt.Fprintf(invocation.stdout, "deriba %s (%s/%s, %s)\n", version, runtime.GOOS, runtime.GOARCH, runtime.Version())
	return exitSuccess
}
