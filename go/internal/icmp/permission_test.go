//go:build unix

package icmp

import (
	"errors"
	"fmt"
	"net"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// These tests do not send packets.

// SocketKindAutomatic opens a raw socket only if the system does not permit or support datagram sockets. It
// returns other errors unchanged, for example the error for a source address that the computer does not have.
func TestAutomaticReturnsOtherErrorsOfTheDatagramSocket(t *testing.T) {
	unassignedSources := map[int]string{4: "192.0.2.77", 6: "2001:db8::77"}
	for _, ipVersion := range []int{4, 6} {
		t.Run(fmt.Sprintf("IPv%d", ipVersion), func(t *testing.T) {
			datagramSocket, err := Listen(ListenOptions{IPVersion: ipVersion, SocketKind: SocketKindUnprivilegedDatagram})
			if err != nil {
				t.Skipf("this machine does not open unprivileged datagram sockets: %v", err)
			}
			datagramSocket.Close()
			for _, needsRouterReplies := range []bool{false, true} {
				if needsRouterReplies && !datagramSocketsDeliverRouterReplies {
					continue // the next test covers the raw socket for router replies
				}
				options := ListenOptions{IPVersion: ipVersion, SourceAddress: unassignedSources[ipVersion], NeedsRouterReplies: needsRouterReplies}
				socket, err := Listen(options)
				if err == nil {
					socket.Close()
					t.Fatalf("%+v: binding an address that this computer does not have succeeded", options)
				}
				if !errors.Is(err, syscall.EADDRNOTAVAIL) {
					t.Fatalf("%+v: %v, want the error EADDRNOTAVAIL", options, err)
				}
				if strings.Contains(err.Error(), "raw socket") || strings.Contains(err.Error(), PermissionHint()) {
					t.Fatalf("%+v: the error mentions a raw socket or permissions: %v", options, err)
				}
			}
		})
	}
}

// The error contains advice about permissions only if the system does not permit raw sockets. Unprivileged
// users get this permission error. For root, a source address that the computer does not have causes a
// different error.
func TestRawSocketForRouterRepliesAdvisesOnPermissionErrorsAlone(t *testing.T) {
	options := ListenOptions{
		IPVersion:          4,
		SocketKind:         SocketKindRaw,
		NeedsRouterReplies: true,
		SourceAddress:      "192.0.2.77",
	}
	socket, err := Listen(options)
	if err == nil {
		socket.Close()
		t.Fatal("binding an address that this computer does not have succeeded")
	}
	isPermissionDenied := errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES)
	hasAdvice := strings.Contains(err.Error(), rawSocketPermissionHint(runtime.GOOS, insideAppSandbox()))
	if hasAdvice != isPermissionDenied {
		t.Fatalf("the error has advice %v, but it reports a permission error %v: %v", hasAdvice, isPermissionDenied, err)
	}
	if !isPermissionDenied && !errors.Is(err, syscall.EADDRNOTAVAIL) {
		t.Fatalf("%v, want the error EADDRNOTAVAIL", err)
	}
}

// The App Sandbox denies raw sockets also to root, so the advice does not suggest to run the recorder as
// root.
func TestRawSocketPermissionHintInsideTheAppSandbox(t *testing.T) {
	inside := rawSocketPermissionHint("darwin", true)
	if strings.Contains(inside, "root") || !strings.Contains(inside, "App Store version") || !strings.Contains(inside, "socket = raw") {
		t.Fatalf("inside the App Sandbox: %q", inside)
	}
	cases := map[string]string{
		"darwin": "Run the recorder as root",
		"linux":  "Allow raw sockets for Deriba with `sudo setcap cap_net_raw+ep $(command -v deriba)`, or run the recorder as root",
	}
	for operatingSystem, want := range cases {
		if got := rawSocketPermissionHint(operatingSystem, false); got != want {
			t.Fatalf("%s: %q, want %q", operatingSystem, got, want)
		}
	}
}

func TestInsideAppSandboxReadsHome(t *testing.T) {
	t.Setenv("HOME", "/Users/ada/Library/Containers/org.deriba.agent/Data")
	if got := insideAppSandbox(); got != (runtime.GOOS == "darwin") {
		t.Fatalf("HOME in a container on %s: %v", runtime.GOOS, got)
	}
	t.Setenv("HOME", "/Users/ada")
	if insideAppSandbox() {
		t.Fatal("HOME outside a container")
	}
}

// The App Sandbox records each attempt to open a raw socket as a violation, so Listen must not try it.
func TestRawSocketErrorInsideTheAppSandbox(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the App Sandbox exists on macOS alone")
	}
	t.Setenv("HOME", "/Users/ada/Library/Containers/org.deriba.agent/Data")
	for _, needsRouterReplies := range []bool{false, true} {
		socket, err := Listen(ListenOptions{IPVersion: 4, SocketKind: SocketKindRaw, NeedsRouterReplies: needsRouterReplies})
		if err == nil {
			socket.Close()
			t.Fatalf("router replies %v: opened a raw socket inside the App Sandbox", needsRouterReplies)
		}
		if !errors.Is(err, errRawSocketInsideAppSandbox) || strings.Contains(err.Error(), "root") {
			t.Fatalf("router replies %v: %v", needsRouterReplies, err)
		}
	}
}

func TestErrorsThatPermitTheRawFallback(t *testing.T) {
	wrapped := func(errno syscall.Errno) error {
		return fmt.Errorf("unprivileged ICMP datagram socket: %w", &net.OpError{Op: "listen", Err: os.NewSyscallError("socket", errno)})
	}
	cases := []struct {
		err                           error
		datagramSocketsAreUnavailable bool
		isPermissionError             bool
	}{
		{wrapped(syscall.EACCES), true, true},
		{wrapped(syscall.EPERM), true, true},
		{wrapped(syscall.EPROTONOSUPPORT), true, false},
		{wrapped(syscall.EPROTOTYPE), true, false},
		{wrapped(syscall.EAFNOSUPPORT), true, false},
		{wrapped(syscall.EADDRNOTAVAIL), false, false},
		{wrapped(syscall.EMFILE), false, false},
		{errors.New("other"), false, false},
		{nil, false, false},
	}
	for _, testCase := range cases {
		if got := datagramSocketsAreUnavailable(testCase.err); got != testCase.datagramSocketsAreUnavailable {
			t.Errorf("datagramSocketsAreUnavailable(%v) = %v", testCase.err, got)
		}
		if got := isPermissionError(testCase.err); got != testCase.isPermissionError {
			t.Errorf("isPermissionError(%v) = %v", testCase.err, got)
		}
	}
}

// The advice names the missing entitlements instead of security software.
func TestAutomaticChoiceInsideTheAppSandbox(t *testing.T) {
	denied := fmt.Errorf("binding ICMP datagram socket: %w", os.NewSyscallError("bind", syscall.EPERM))
	if rawFallbackIsAllowed(denied, true) {
		t.Fatal("the raw fallback is allowed inside the App Sandbox")
	}
	if !rawFallbackIsAllowed(denied, false) {
		t.Fatal("the raw fallback is not allowed outside the App Sandbox")
	}
	hint := permissionHint("darwin", true)
	if !strings.Contains(hint, "com.apple.security.network.server") || strings.Contains(hint, "security program") {
		t.Fatalf("hint inside the App Sandbox: %q", hint)
	}
	if hint := permissionHint("darwin", false); !strings.Contains(hint, "security program") {
		t.Fatalf("hint outside the App Sandbox: %q", hint)
	}
}
