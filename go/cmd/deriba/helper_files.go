package main

// This file installs the helper, which performs repairs as root. All its files must belong to root.
// Otherwise, a program of the user could replace them and run its own code as root.

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"text/template"
	"time"

	"deriba/internal/company"
	"deriba/internal/repair"
	"deriba/internal/system"
)

const helperLabel = "org.deriba.helper"

// helperFiles contains the paths of the helper. Tests use other paths.
type helperFiles struct {
	program    string
	launchFile string
	socket     string
	directory  string
	log        string
	// owner is the ID of the user who must own the files. It is 0 (root) except in tests.
	owner int
	// run runs a system command and returns its output.
	run func(ctx context.Context, program string, arguments ...string) (string, error)
}

// installedHelper returns the paths on the real computer.
func installedHelper() helperFiles {
	return helperFiles{
		program:    "/Library/PrivilegedHelperTools/" + helperLabel,
		launchFile: "/Library/LaunchDaemons/" + helperLabel + ".plist",
		socket:     repair.HelperSocket,
		directory:  repair.HelperDirectory,
		log:        "/Library/Logs/DeribaHelper.log",
		run: func(ctx context.Context, program string, arguments ...string) (string, error) {
			output, err := exec.CommandContext(ctx, program, arguments...).CombinedOutput()
			if err != nil {
				return "", fmt.Errorf("%s: %w: %s", program, err, strings.TrimSpace(string(output)))
			}
			return string(output), nil
		},
	}
}

// companyState returns the path at which the recorder for all users stores the rules of the company's server.
// These rules can only restrict the helper. If the file does not exist, only the rules of the configuration
// profile apply.
func (files helperFiles) companyState() string {
	return filepath.Join(filepath.Dir(files.directory), "state", "deriba", nameOfCompanyState)
}

// limits combines the rules of the configuration profile, of the company's server and of the administrator of
// this Mac. The helper must check them itself, because a user can send requests to it without the `deriba`
// command.
func (files helperFiles) limits(ctx context.Context, runner system.Runner) repair.CompanyRules {
	rules := company.ReadState(files.companyState()).Limit(repair.ReadCompanyRules(ctx, runner))
	return rules.WithAdministrator(filepath.Join(filepath.Dir(files.directory), "config", "deriba", nameOfRules))
}

var launchFileTemplate = template.Must(template.New("launchd").Funcs(template.FuncMap{"xml": escapeXML}).Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>{{xml .Label}}</string>
	<key>ProgramArguments</key>
	<array>
		<string>{{xml .Program}}</string>
		<string>helper</string>
		<string>run</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<true/>
	<key>StandardErrorPath</key>
	<string>{{xml .Log}}</string>
</dict>
</plist>
`))

const (
	launchctl = "/bin/launchctl"
	codesign  = "/usr/bin/codesign"
	// helperStartTime is the maximum time until the helper responds after its installation.
	helperStartTime = 10 * time.Second
)

// install copies the program at source to its place and starts it. It replaces an existing helper.
func (files helperFiles) install(ctx context.Context, source string) error {
	for _, directory := range []string{filepath.Dir(files.program), filepath.Dir(files.launchFile)} {
		err := files.checkDirectory(directory)
		if err != nil {
			return err
		}
	}
	program, err := os.ReadFile(source)
	if err != nil {
		return fmt.Errorf("Deriba could not read its own program: %w", err)
	}
	err = files.write(files.program+".new", program, 0o755)
	if err != nil {
		return err
	}
	// Check the signature of the copy, before it replaces the installed program.
	_, err = files.run(ctx, codesign, "--verify", "--strict", files.program+".new")
	if err != nil {
		_ = os.Remove(files.program + ".new")
		return fmt.Errorf("Deriba did not install the helper, because the program is damaged (%w). Install Deriba again, then repeat this command", err)
	}
	var launchFile bytes.Buffer
	err = launchFileTemplate.Execute(&launchFile, map[string]string{"Label": helperLabel, "Program": files.program, "Log": files.log})
	if err != nil {
		return err
	}
	files.stop(ctx)
	err = os.Rename(files.program+".new", files.program)
	if err != nil {
		return err
	}
	err = files.write(files.launchFile, launchFile.Bytes(), 0o644)
	if err != nil {
		return err
	}
	_, err = files.run(ctx, launchctl, "bootstrap", "system", files.launchFile)
	if err != nil {
		return fmt.Errorf("macOS could not start the helper: %w", err)
	}
	return files.waitUntilRunning(ctx)
}

// checkDirectory creates the directory if necessary, and checks that only root can write to it.
func (files helperFiles) checkDirectory(path string) error {
	err := os.MkdirAll(path, 0o755)
	if err != nil {
		return err
	}
	information, err := os.Lstat(path)
	if err != nil {
		return err
	}
	status, isSystem := information.Sys().(*syscall.Stat_t)
	isSafe := information.IsDir() && isSystem && int(status.Uid) == files.owner && information.Mode().Perm()&0o022 == 0
	if !isSafe {
		return fmt.Errorf("Deriba did not install the helper, because other users can change %s. This path must be a directory that belongs to root and that only root can change", path)
	}
	return nil
}

// write replaces the file at path. It deletes an existing file first, so that it cannot write to the target
// of a symbolic link.
func (files helperFiles) write(path string, content []byte, permissions fs.FileMode) error {
	err := os.Remove(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, permissions)
	if err != nil {
		return err
	}
	_, writeErr := file.Write(content)
	// The umask can have removed permissions when the file was created.
	err = errors.Join(writeErr, file.Chmod(permissions), file.Chown(files.owner, -1), file.Close())
	if err != nil {
		return fmt.Errorf("Deriba could not write the file %s: %w", path, err)
	}
	return nil
}

func (files helperFiles) stop(ctx context.Context) {
	files.unload(ctx, "system/"+helperLabel)
}

// unload stops a service and waits until launchd has unloaded it. Before that, launchd refuses to load a
// service with the same label. unload ignores errors, because the service may not be running.
func (files helperFiles) unload(ctx context.Context, name string) {
	_, _ = files.run(ctx, launchctl, "bootout", name)
	deadline := time.Now().Add(serviceUnloadSeconds * time.Second)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		_, err := files.run(ctx, launchctl, "print", name)
		if err != nil {
			return
		}
		time.Sleep(serviceUnloadPollInterval)
	}
}

func (files helperFiles) waitUntilRunning(ctx context.Context) error {
	client := repair.HelperClient{SocketPath: files.socket}
	deadline := time.Now().Add(helperStartTime)
	for !client.IsRunning() {
		if time.Now().After(deadline) || ctx.Err() != nil {
			return fmt.Errorf("the helper is installed but not responding. Look for the reason in the log file %s", files.log)
		}
		time.Sleep(100 * time.Millisecond)
	}
	return nil
}

// uninstall undoes the repairs that are still in effect and deletes all files of the helper.
func (files helperFiles) uninstall(ctx context.Context, engine *repair.Engine) error {
	files.stop(ctx)
	err := engine.TakeBackAll(ctx, func(repair.Record) {})
	if err != nil {
		return fmt.Errorf("Deriba stopped the helper but did not delete its files, because it could not undo all temporary repairs: %w", err)
	}
	var problems []error
	for _, path := range []string{files.launchFile, files.program, files.socket, files.log} {
		err = os.Remove(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			problems = append(problems, err)
		}
	}
	problems = append(problems, os.RemoveAll(files.directory))
	return errors.Join(problems...)
}

func (files helperFiles) isInstalled() bool {
	_, err := os.Lstat(files.launchFile)
	return err == nil
}
