package agents

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// longestOutput is the limit in bytes. Normal responses are much shorter.
const longestOutput = 1 << 20

const standardTimeToEnd = 2 * time.Second

// timeToEnd is the time between SIGTERM and SIGKILL. The tests shorten it.
var timeToEnd = standardTimeToEnd

var errTooMuchOutput = errors.New("the output of the program is too long")

// process describes one run of an agent. The prompt is passed in the input, because other users can read the
// arguments.
type process struct {
	program     string
	arguments   []string
	environment []string
	directory   string
	input       string
	// family is the path of the file with the running processes (see Toolbox.Processes).
	family string
}

// run returns the output. When the agent exits, run also ends all programs that the agent started.
func (process process) run(ctx context.Context) (string, error) {
	ctx, stop := context.WithCancelCause(ctx)
	defer stop(nil)
	output := &limitedBuffer{tooMuch: func() { stop(errTooMuchOutput) }}
	command := exec.CommandContext(ctx, process.program, process.arguments...)
	command.Env, command.Dir = process.environment, process.directory
	command.Stdin, command.Stdout = strings.NewReader(process.input), output
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	family := &family{path: process.family}
	command.Cancel = func() error {
		if family.signal(syscall.SIGTERM) {
			return nil
		}
		return syscall.Kill(-command.Process.Pid, syscall.SIGTERM)
	}
	command.WaitDelay = timeToEnd
	err := command.Start()
	if err != nil {
		return "", err
	}
	family.begin(command.Process.Pid)
	stopWatching := family.watch()
	err = command.Wait()
	stopWatching()
	_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
	_ = family.end()
	if cause := context.Cause(ctx); cause != nil {
		return "", cause
	}
	return output.content.String(), err
}

// limitedBuffer limits the size of the output. It does not embed bytes.Buffer, because the method ReadFrom
// would bypass the limit.
type limitedBuffer struct {
	content bytes.Buffer
	tooMuch func()
}

func (buffer *limitedBuffer) Write(content []byte) (int, error) {
	if buffer.content.Len()+len(content) > longestOutput {
		buffer.tooMuch()
		return 0, io.ErrShortWrite
	}
	return buffer.content.Write(content)
}
