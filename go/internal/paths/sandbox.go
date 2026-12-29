package paths

import (
	"path/filepath"
	"strings"
)

// AppSandboxContainer returns the data directory of the App Sandbox container of this process. The second
// result is false outside the sandbox. The function examines HOME, which macOS sets to
// ~/Library/Containers/ID/Data for sandboxed apps. The variable APP_SANDBOX_CONTAINER_ID is not suitable,
// because the programs that the app starts do not inherit it.
func AppSandboxContainer(operatingSystem string, home string) (string, bool) {
	if operatingSystem != "darwin" || !filepath.IsAbs(home) {
		return "", false
	}
	dataDirectory := filepath.Clean(home)
	containerDirectory := filepath.Dir(dataDirectory)
	containersDirectory := filepath.Dir(containerDirectory)
	libraryDirectory := filepath.Dir(containersDirectory)
	isContainer := filepath.Base(dataDirectory) == "Data" &&
		filepath.Base(containersDirectory) == "Containers" &&
		filepath.Base(libraryDirectory) == "Library" &&
		filepath.Base(containerDirectory) != "Containers"
	if !isContainer {
		return "", false
	}
	return dataDirectory, true
}

// appGroupVariable names the app group of the App Store app. The app and its login agent have separate App
// Sandbox containers, but both can access the container of the group. It therefore contains the
// configuration, the data and the state of Deriba.
const appGroupVariable = "DERIBA_APP_GROUP"

// appGroupContainer returns ~/Library/Group Containers/GROUP on macOS. If the group is invalid, container is
// empty and problem explains why, as a clause that is appended to the reason of a path.
func appGroupContainer(operatingSystem string, group string, home string) (container string, problem string) {
	if group == "" {
		return "", ""
	}
	if operatingSystem != "darwin" {
		return "", ", because " + appGroupVariable + " applies only to macOS"
	}
	if group == "." || group == ".." || strings.ContainsRune(group, '/') {
		return "", ", because " + appGroupVariable + " is not the identifier of an app group"
	}
	userHome := home
	if sandboxContainer, isSandboxed := AppSandboxContainer(operatingSystem, home); isSandboxed {
		// sandboxContainer is ~/Library/Containers/ID/Data.
		userHome = filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(sandboxContainer))))
	}
	if !filepath.IsAbs(userHome) {
		return "", ", because HOME is not an absolute path"
	}
	return filepath.Join(userHome, "Library", "Group Containers", group), ""
}

// appBundleContents returns the Contents directory of the app bundle whose Contents/Helpers or Contents/MacOS
// contains executable. The second result is false for other programs and on Linux. The App Store app contains
// the bundle of its login agent, which has its own copy of Deriba in Contents/Helpers (see
// wiki/developers/app-store.md).
func appBundleContents(operatingSystem string, executable string) (string, bool) {
	if operatingSystem != "darwin" || !filepath.IsAbs(executable) {
		return "", false
	}
	programDirectory := filepath.Dir(filepath.Clean(executable))
	contentsDirectory := filepath.Dir(programDirectory)
	bundleName := filepath.Base(filepath.Dir(contentsDirectory))
	isBundled := (filepath.Base(programDirectory) == "Helpers" || filepath.Base(programDirectory) == "MacOS") &&
		filepath.Base(contentsDirectory) == "Contents" &&
		strings.HasSuffix(bundleName, ".app") && bundleName != ".app"
	if !isBundled {
		return "", false
	}
	return contentsDirectory, true
}

// AppBundleWorkerProgram returns Contents/Helpers/deriba of the app bundle that contains executable. The
// daemon starts this program as the worker. Outside app bundles, the second result is false, and the daemon
// starts the running Deriba program instead.
//
// The login agent cannot be the worker. It has its own sandbox entitlements, because launchd starts it, and
// the App Sandbox terminates such a program if a sandboxed process starts it. The copy in Contents/Helpers
// inherits the sandbox of the daemon.
func AppBundleWorkerProgram(operatingSystem string, executable string) (string, bool) {
	contents, isBundled := appBundleContents(operatingSystem, executable)
	if !isBundled {
		return "", false
	}
	return filepath.Join(contents, "Helpers", "deriba"), true
}
