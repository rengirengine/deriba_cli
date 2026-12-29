package agents

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"deriba/internal/company"
)

// separate starts a program in a new session, as Codex does for each command.
const separate = `
perl -MPOSIX -e 'POSIX::setsid(); $SIG{TERM} = "IGNORE"; open(F, ">", "$ARGV[0]/child"); print F $$; close F; sleep 1 while 1' "$here" &
echo $$ > "$here/parent"
while [ ! -s "$here/child" ]; do sleep 0.01; done
`

func TestACommandInItsOwnSessionEndsWithTheTask(t *testing.T) {
	for name, test := range map[string]struct {
		behavior string
		isStop   bool
	}{
		"after a stop": {separate + "while :; do sleep 0.1; done", true},
		// The sleep of 0.5 seconds allows several calls of look before the agent exits.
		"after a normal end": {separate + "exec < /dev/null > /dev/null 2>&1; sleep 0.5", false},
	} {
		t.Run(name, func(t *testing.T) {
			office := openOffice(t)
			office.write(t, "behavior", test.behavior)
			office.tasks = []company.Task{{ID: look, Agent: "codex", Level: "look", Text: "Look."}}
			office.onQuestion = func(question company.TaskQuestion) {
				if _, err := os.Stat(filepath.Join(office.directory, "child")); err == nil && question.Running == look {
					office.isStopped = test.isStop
				}
			}
			defer office.open(t)()
			eventually(t, "the result", func() bool { _, isThere := office.result(look); return isThere })
			office.requireNoProgram(t)
		})
	}
}

func TestAnAgentEndsAfterACrashOfDeriba(t *testing.T) {
	office := openOffice(t)
	office.worker.Toolbox.Processes = filepath.Join(office.directory, "state", "processes.json")
	office.write(t, "behavior", stubborn)
	command := exec.Command(office.permission.Programs[Claude])
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stranger := exec.Command("sleep", "60")
	err := errors.Join(command.Start(), stranger.Start())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = errors.Join(stranger.Process.Kill(), stranger.Wait()) }()
	go func() { _ = command.Wait() }()
	left := &family{path: office.worker.Toolbox.Processes}
	left.begin(command.Process.Pid)
	eventually(t, "the start of the child", func() bool {
		_, err := os.Stat(filepath.Join(office.directory, "child"))
		return err == nil
	})
	left.look()
	// The process ID of this member now belongs to another program.
	left.members = append(left.members, member{Number: stranger.Process.Pid, StartedMicroseconds: 1})
	left.write()

	stop := office.open(t)
	office.requireNoProgram(t)
	stop()
	if err = stranger.Process.Signal(syscall.Signal(0)); err != nil {
		t.Errorf("Deriba ended a program of somebody else: %v", err)
	}
	if _, err = os.Stat(left.path); err == nil {
		t.Error("the file of the processes is still there")
	}
}
