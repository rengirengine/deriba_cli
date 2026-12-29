package main

// This file runs the notifier app for macOS (contrib/macos/notifier) in order to check or request the
// permission for notifications. The daemon uses the same app to show the alerts.

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"deriba/internal/config"
)

// notifierTimeout limits the runtime of the notifier app. The app waits for two responses of macOS, for at
// most 30 seconds each.
const notifierTimeout = 70 * time.Second

// installedNotifier returns the path of the notifier app. The second result is false on Linux or if the app
// is not installed.
func installedNotifier(invocation *invocation) (string, bool) {
	notifierProgram := invocation.paths.NotifierProgram.Path
	_, err := os.Stat(notifierProgram)
	return notifierProgram, err == nil && runtime.GOOS == "darwin"
}

// askForNotificationPermission requests the permission for notifications while the user is at the computer.
// Otherwise, macOS would request it at the first alert. That alert would be lost if the user did not respond
// within 30 seconds, because the daemon does not send it again.
func askForNotificationPermission(invocation *invocation, configuration *config.Configuration) {
	notifierProgram, isInstalled := installedNotifier(invocation)
	if !isInstalled || !isTerminal(invocation.stdout) {
		return
	}
	hasDesktopRecipient := slices.ContainsFunc(configuration.AlertRecipients(), func(recipient config.Recipient) bool {
		return recipient.Kind == config.RecipientDesktopNotification
	})
	if !hasDesktopRecipient {
		return
	}
	err := runNotifier(notifierProgram, "--ask", invocation.stdout)
	if err != nil {
		fmt.Fprintf(invocation.stderr, "deriba: note: %v\n", err)
	}
}

// runNotifier runs the notifier app with --ask or --check and copies its standard output to output. If macOS
// does not show the notifications, the error contains the reason that the app printed.
func runNotifier(notifierProgram string, option string, output io.Writer) error {
	ctx, cancel := context.WithTimeout(context.Background(), notifierTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, notifierProgram, option)
	command.Stdout = output
	var standardError strings.Builder
	command.Stderr = &standardError
	err := command.Run()
	if err == nil {
		return nil
	}
	reason, _, _ := strings.Cut(strings.TrimPrefix(standardError.String(), "deriba-notifier: "), "\n")
	if reason == "" {
		reason = fmt.Sprintf("the program %s failed: %v", notifierProgram, err)
	}
	return fmt.Errorf("macOS does not show the notifications of Deriba: %s", reason)
}
