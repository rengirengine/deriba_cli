package agents

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"deriba/internal/company"
)

const (
	longestWait = time.Minute
	longestRun  = 10 * time.Minute
	// longestSilence is the time after which the server considers a task lost. The Mac then also stops the task,
	// because the company can no longer stop it.
	longestSilence = 5 * time.Minute
	// timeOfReport is how long the Mac tries to send a result.
	timeOfReport = 10 * time.Minute
	// timeoutOfGoodbye is short, because the user may be logging out.
	timeoutOfGoodbye = 3 * time.Second
	// LongestGoodbye is the maximum time that Work needs after its context is canceled. The exit timeout of
	// launchd must be longer.
	LongestGoodbye = standardTimeToEnd + timeoutOfGoodbye
)

// shortestWait limits the request rate to the server. The tests shorten it.
var shortestWait = 5 * time.Second

var (
	errStopped = errors.New("the task was stopped")
	errTimeout = errors.New("the task took too long")
)

// Worker requests tasks from the company and runs them one after the other.
type Worker struct {
	Toolbox Toolbox
	History History
	// User is the short name of the macOS account.
	User string
	// Permission is called before each request and each task, so that a refusal takes effect immediately.
	Permission func(ctx context.Context) Permission
	// Connect returns the client for the company, or company.ErrNoMember.
	Connect func() (*company.Client, error)
	// Show notifies the user that a task starts.
	Show   func(task Task)
	Report func(err error)
	Now    func() time.Time

	// present is the running task, or nil.
	present *run
	// heardUnixSeconds is the time of the latest response of the company. It is wall-clock time, which continues
	// while the Mac sleeps, so that a task does not resume after a night.
	heardUnixSeconds int64
}

type run struct {
	task  Task
	stop  context.CancelCauseFunc
	ended chan outcome
}

type outcome struct {
	answer answer
	err    error
}

// Work runs until the context is canceled or the permission for tasks is withdrawn.
func (worker *Worker) Work(ctx context.Context) {
	worker.closeInterrupted()
	for {
		wait, isAllowed := worker.once(ctx)
		var ended chan outcome
		if worker.present != nil {
			ended = worker.present.ended
		}
		if !isAllowed || ctx.Err() != nil {
			worker.goodbye(ended)
			return
		}
		select {
		case <-ctx.Done():
		case result := <-ended:
			worker.finish(result)
		case <-time.After(wait):
		}
	}
}

// goodbye stops the current task with all its programs and sends the result to the company.
func (worker *Worker) goodbye(ended chan outcome) {
	if ended == nil {
		return
	}
	worker.present.stop(errStopped)
	worker.finish(<-ended)
	ctx, stop := context.WithTimeout(context.Background(), timeoutOfGoodbye)
	defer stop()
	client, err := worker.Connect()
	if err == nil {
		worker.sendResults(ctx, client)
	}
}

// closeInterrupted marks the tasks as stopped that were running when Deriba crashed, and ends their programs.
func (worker *Worker) closeInterrupted() {
	now := worker.Now()
	tasks, err := worker.History.Read(now)
	err = errors.Join(err, EndLeftovers(worker.Toolbox.Processes))
	if err != nil {
		worker.Report(err)
	}
	for _, task := range tasks {
		if task.State == StateRunning {
			task.State, task.EndedUnixSeconds = StateStopped, now.Unix()
			_ = worker.store(task)
		}
	}
}

// once sends one request to the company. It returns the time until the next request, and false if tasks are
// no longer allowed.
func (worker *Worker) once(ctx context.Context) (time.Duration, bool) {
	permission := worker.Permission(ctx)
	if permission.Level == LevelNever {
		return 0, false
	}
	now := worker.Now()
	question := company.TaskQuestion{User: worker.User, Agents: []string{}, Level: string(permission.Level)}
	for _, name := range permission.Installed() {
		question.Agents = append(question.Agents, string(name))
	}
	if worker.present != nil {
		question.Running = worker.present.task.ID
		switch {
		case !permission.allows(worker.present.task), now.Unix()-worker.heardUnixSeconds > int64(longestSilence.Seconds()):
			worker.present.stop(errStopped)
		case now.Unix()-worker.present.task.StartedUnixSeconds > int64(longestRun.Seconds()):
			worker.present.stop(errTimeout)
		}
	}
	client, err := worker.Connect()
	var reply company.TaskReply
	if err == nil {
		worker.sendResults(ctx, client)
		reply, err = client.NextTask(ctx, question)
	}
	if err != nil {
		isMember := !errors.Is(err, company.ErrNoMember) && !errors.Is(err, company.ErrRemoved)
		if !isMember && worker.present != nil {
			worker.present.stop(errStopped)
		}
		if isMember && ctx.Err() == nil {
			worker.Report(err)
		}
		return longestWait, true
	}
	worker.heardUnixSeconds = now.Unix()
	switch {
	case reply.Stop && worker.present != nil:
		worker.present.stop(errStopped)
	case reply.Task != nil && worker.present == nil:
		worker.begin(ctx, client, *reply.Task)
	}
	return min(max(time.Duration(reply.NextSeconds)*time.Second, shortestWait), longestWait), true
}

func (worker *Worker) begin(ctx context.Context, client *company.Client, ordered company.Task) {
	now := worker.Now()
	earlier, err := worker.History.Read(now)
	isKnown := slices.ContainsFunc(earlier, func(task Task) bool { return task.ID == ordered.ID })
	if err != nil || isKnown || !identifier.MatchString(ordered.ID) {
		worker.Report(errors.Join(fmt.Errorf("Deriba did not start the task %q of the company", ordered.ID), err))
		return
	}
	if tasksOfLastHour(earlier, now) >= mostTasksPerHour {
		// These tasks are not stored, because the file could otherwise grow without a limit.
		err = client.EndTask(ctx, ordered.ID, company.TaskResult{State: string(StateRefused), Reason: string(ReasonTooMany)})
		if err != nil {
			worker.Report(err)
		}
		return
	}
	// The user may have withdrawn the permission during the request.
	permission := worker.Permission(ctx)
	task, order, err := accept(ordered, permission, earlier, now)
	// The user must be able to see each task in the history. If the task cannot be stored, it does not run.
	storeErr := worker.store(task)
	if storeErr != nil {
		return
	}
	runContext, stop := context.WithCancelCause(ctx)
	worker.present = &run{task: task, stop: stop, ended: make(chan outcome, 1)}
	if err != nil {
		worker.finish(outcome{err: err})
		return
	}
	worker.Show(task)
	ended := worker.present.ended
	go func() {
		runContext, stop := context.WithTimeoutCause(runContext, longestRun, errTimeout)
		defer stop()
		result, err := answer{}, worker.Toolbox.Check(runContext, task.Agent, permission)
		if err == nil {
			result, err = worker.Toolbox.run(runContext, task.Agent, permission, task.Level, order)
		}
		if cause := context.Cause(runContext); cause != nil {
			err = cause
		}
		ended <- outcome{answer: result, err: err}
	}()
}

// finish stores the result of the current task. The next call of once sends it.
func (worker *Worker) finish(result outcome) {
	task := worker.present.task
	worker.present.stop(nil)
	worker.present = nil
	task.EndedUnixSeconds = worker.Now().Unix()
	task.State, task.Reason = stateOf(result.err)
	task.Answer = clean(result.answer.Answer, longestAnswer)
	if task.State == StateDone && task.Level == LevelLook {
		task.Proposal = clean(result.answer.Proposal, longestProposal+1)
		if len([]rune(task.Proposal)) > longestProposal {
			// Discard a proposal that is too long, because administrators must not approve a truncated one.
			task.Proposal = ""
			notice := fmt.Sprintf("Deriba deleted the proposed change, because it had more than %d characters. "+
				"Administrators can approve only complete proposals.\n\n", longestProposal)
			task.Answer = clean(notice+task.Answer, longestAnswer)
		}
	}
	_ = worker.store(task)
}

func stateOf(err error) (State, Reason) {
	var problem Problem
	switch {
	case err == nil:
		return StateDone, ""
	case errors.Is(err, errTimeout):
		return StateFailed, ReasonTimeout
	case errors.Is(err, errStopped), errors.Is(err, context.Canceled):
		return StateStopped, ""
	case errors.As(err, &problem):
		return StateRefused, problem.Reason
	}
	return StateFailed, ReasonFailed
}

// store also reports the error that it returns.
func (worker *Worker) store(task Task) error {
	err := worker.History.Put(task, worker.Now())
	if err != nil {
		worker.Report(fmt.Errorf("Deriba could not store a task of the company: %w", err))
	}
	return err
}

// sendResults sends the results that the server has not accepted yet.
func (worker *Worker) sendResults(ctx context.Context, client *company.Client) {
	now := worker.Now()
	tasks, err := worker.History.Read(now)
	if err != nil {
		worker.Report(err)
	}
	for _, task := range tasks {
		isLate := now.Sub(time.Unix(task.EndedUnixSeconds, 0)) > timeOfReport
		if task.State == StateRunning || task.IsReported || isLate {
			continue
		}
		err = client.EndTask(ctx, task.ID, company.TaskResult{
			State: string(task.State), Reason: string(task.Reason), Answer: task.Answer, Proposal: task.Proposal,
		})
		if err != nil {
			worker.Report(err)
			return
		}
		task.IsReported = true
		_ = worker.store(task)
	}
}
