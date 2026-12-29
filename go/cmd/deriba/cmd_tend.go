package main

// This file contains the hidden command `deriba tend`, which the daemon runs in addition to the worker. It
// makes the repairs that the rules permit without a confirmation.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"time"

	"deriba/internal/repair"
	"deriba/internal/watch"
)

const tendUsage = `usage: deriba tend [--until-done]

Make the repairs that you or your company allowed Deriba to make automatically,
and undo temporary repairs as soon as the previous settings work again. The
recorder runs this command and ends it by closing the standard input.

options:
  --until-done  undo the temporary repairs without making new repairs, then
                exit. Other commands use this option if the recorder is not
                running.`

// longestEndOfTending is the maximum time between the end of the daemon and the exit of this process. In this
// time, an interrupted repair restores the previous settings.
const longestEndOfTending = time.Minute

func runTend(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("tend")
	isUntilDone := flagSet.Bool("until-done", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, tendUsage, problem)
	}
	ctx, stop := repairContext()
	defer stop()
	desk, err := openRepairDesk(ctx, invocation)
	if err != nil {
		// The process continues, because the user can correct the rules while it runs.
		printFailure(invocation, "%v", err)
	}
	if *isUntilDone {
		return tendUntilDone(ctx, desk)
	}
	beginTrial(invocation)
	hasEnded := make(chan struct{})
	defer close(hasEnded)
	go func() {
		_, _ = io.Copy(io.Discard, invocation.stdin)
		stop()
		select {
		case <-hasEnded:
		case <-time.After(longestEndOfTending):
			os.Exit(exitFailure)
		}
	}()
	logbook := &watch.Logbook{
		Path: filepath.Join(invocation.paths.StateDirectory.Path, "repairs", "logged.json"),
		Send: func(description string, details map[string]any) error {
			_, err := newDaemonClient(invocation.paths.DaemonSocket.Path).recordEvent("repair", description, details)
			return err
		},
	}
	readRules := func(ctx context.Context) (repair.Rules, error) {
		return readRepairRules(ctx, invocation, desk.crew.Own, desk.rulesPath)
	}
	report := func(err error) { printFailure(invocation, "tend: %v", err) }
	watcher := watch.New(desk.crew, readRules, logbook, report)
	var group sync.WaitGroup
	group.Go(func() { desk.recommendUntilEnd(ctx, report) })
	group.Go(func() { newCompanyContact(desk, report).runUntilEnd(ctx) })
	watcher.Run(ctx)
	group.Wait()
	return exitSuccess
}

// tendUntilDone waits until the temporary repairs of this user can end, and then ends them. Repairs of the
// helper are not included, because the helper ends them itself.
func tendUntilDone(ctx context.Context, desk *repairDesk) int {
	engine := desk.crew.Own
	release, err := engine.LockTending()
	if errors.Is(err, repair.ErrBusy) {
		// Another process already ends the repairs.
		return exitSuccess
	}
	if err != nil {
		return printFailure(desk.invocation, "tend: %v", err)
	}
	defer release()
	for {
		err := engine.Tend(ctx, func(repair.Record) {})
		if err != nil {
			printFailure(desk.invocation, "tend: %v", err)
		}
		isNecessary, err := engine.HasOpenRepairs()
		if err != nil {
			return printFailure(desk.invocation, "tend: %v", err)
		}
		if !isNecessary || engine.Pause(ctx, repair.TimeBetweenTends) != nil {
			return exitSuccess
		}
	}
}

// startTending starts a background process that ends the temporary repairs. Tests replace this function.
var startTending = startTendingProcess

func startTendingProcess(invocation *invocation) error {
	command := exec.Command(invocation.executable, "tend", "--until-done")
	command.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	err := command.Start()
	if err != nil {
		return err
	}
	// `deriba mcp` can run for days. Without Wait, the process would remain in the process table after its end.
	go func() { _ = command.Wait() }()
	return nil
}

// tendWithoutDaemon calls startTending if there are open repairs. It does not start a process if a recorder
// of this user is running, because the recorder ends the repairs itself. The app calls this function every
// few seconds. Therefore, it also checks whether such a process already exists.
func (desk *repairDesk) tendWithoutDaemon() error {
	engine := desk.crew.Own
	isNecessary, err := engine.HasOpenRepairs()
	if err != nil || !isNecessary {
		return err
	}
	located := desk.invocation.paths
	if located.StateDirectory.Path == located.OwnStateDirectory.Path && isRecorderRunning(desk.invocation) {
		return nil
	}
	release, err := engine.LockTending()
	if errors.Is(err, repair.ErrBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	release()
	return startTending(desk.invocation)
}

// tendAfterRecorder ensures that the temporary repairs end after the user stopped the recorder.
func tendAfterRecorder(ctx context.Context, invocation *invocation) {
	desk, err := openRepairDesk(ctx, invocation)
	err = errors.Join(err, desk.tendWithoutDaemon())
	if err != nil {
		fmt.Fprintf(invocation.stderr, "deriba: note: %v\n", err)
	}
	records, err := desk.crew.Own.Records()
	if err == nil && slices.ContainsFunc(records, repair.Record.IsDetour) {
		fmt.Fprintln(invocation.stdout, "Your Mac still uses the settings of a temporary repair. Deriba will restore your previous settings in the background as soon as they work again. Run `deriba undo` to restore them now.")
	}
}
