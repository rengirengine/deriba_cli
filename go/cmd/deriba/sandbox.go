package main

// Deriba can run inside the App Sandbox if a Mac app contains it. The app registers the login service, and
// Deriba cannot access files outside its container. The functions in this file adapt the messages to this
// situation.

import (
	"runtime"

	"deriba/internal/paths"
)

// appSandboxContainer returns the data directory of the App Sandbox container. The second result is false if
// Deriba does not run inside the App Sandbox.
func appSandboxContainer(invocation *invocation) (string, bool) {
	return paths.AppSandboxContainer(runtime.GOOS, invocation.environment("HOME"))
}

// refuseServiceInsideAppSandbox prints an error and returns the exit code if Deriba runs inside the App
// Sandbox. launchctl would otherwise load the service file from the container instead of
// ~/Library/LaunchAgents. Outside the sandbox, the second result is false.
func refuseServiceInsideAppSandbox(invocation *invocation, action string) (int, bool) {
	_, isSandboxed := appSandboxContainer(invocation)
	if !isSandboxed {
		return exitSuccess, false
	}
	return printFailure(invocation, "this command cannot %s the login service inside the App Sandbox, where the app registers the service itself. Use the setting \"Start recording at login\" in the app", action), true
}

// sandboxProgramNote is a note of `deriba doctor`. Deriba cannot detect which alert programs the sandbox
// blocks, because it can read the attributes of all files (see wiki/developers/app-store.md).
const sandboxProgramNote = "Inside the App Sandbox, macOS starts alert programs only from the folders of the system, from /Library, from /Applications, " +
	"and from the folder of the app group in ~/Library/Application Scripts. Run `deriba alerts send-test` to see whether macOS blocks one of your programs."
