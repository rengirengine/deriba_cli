package company

import (
	"context"
	"os"
	"os/user"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"deriba/internal/system"
)

var numberOfMac = regexp.MustCompile(`"IOPlatformUUID" = "([0-9A-Fa-f-]+)"`)

func hardwareNumber(ctx context.Context, runner system.Runner) (string, error) {
	text, err := runner.Run(ctx, "ioreg", "-rd1", "-c", "IOPlatformExpertDevice")
	if err != nil {
		return "", err
	}
	found := numberOfMac.FindStringSubmatch(text)
	if found == nil {
		return "", nil
	}
	return found[1], nil
}

// Describe returns the data that the company receives about this computer. Values that cannot be read remain
// empty.
func Describe(ctx context.Context, runner system.Runner, version string) Computer {
	computer := Computer{DeribaVersion: version, Person: personAtScreen()}
	name, err := runner.Run(ctx, "scutil", "--get", "ComputerName")
	computer.Name = strings.TrimSpace(name)
	if err != nil || computer.Name == "" {
		computer.Name, _ = os.Hostname()
	}
	computer.Model, _ = unix.Sysctl("hw.model")
	computer.OSVersion, _ = unix.Sysctl("kern.osproductversion")
	isVirtual, err := unix.SysctlUint32("kern.hv_vmm_present")
	computer.IsVirtual = err == nil && isVirtual == 1
	battery, err := runner.Run(ctx, "ioreg", "-rd1", "-c", "AppleSmartBattery")
	computer.IsPortable = err == nil && strings.Contains(battery, "AppleSmartBattery")
	// A Mac without a battery and without a user at the screen is probably a server. An administrator can
	// correct this in the dashboard.
	computer.IsServer = computer.Person == "" && !computer.IsPortable
	return computer
}

// personAtScreen returns the full name of the user who is logged in at the screen, or an empty string.
func personAtScreen() string {
	information, err := os.Stat("/dev/console")
	if err != nil {
		return ""
	}
	status, isSystem := information.Sys().(*syscall.Stat_t)
	if !isSystem || status.Uid == 0 {
		return ""
	}
	person, err := user.LookupId(strconv.FormatUint(uint64(status.Uid), 10))
	if err != nil {
		return ""
	}
	return person.Name
}
