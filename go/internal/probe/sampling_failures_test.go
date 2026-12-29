package probe

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"syscall"
	"testing"

	"deriba/internal/icmp"
	"deriba/internal/sampler"
)

// failureCase is an error on an operating system and the reason that the sampler must receive for it.
type failureCase struct {
	operatingSystem string
	err             error
	// hasRoute is true if the system has a route to the destination. hasAnswered is true if a destination of the
	// same kind has responded.
	hasRoute    bool
	hasAnswered bool
	want        sampler.Reason
}

// systemErrorCases contains the errors that have the same meaning for echo requests and checks. errorOf wraps
// the error of the system in the error of an operation.
func systemErrorCases(errorOf func(errno syscall.Errno) error) []failureCase {
	var cases []failureCase
	for _, operatingSystem := range []string{"darwin", "linux"} {
		cases = append(cases,
			failureCase{operatingSystem, errorOf(syscall.EPERM), true, true, sampler.ReasonBlocked},
			failureCase{operatingSystem, errorOf(syscall.EACCES), true, true, sampler.ReasonBlocked},
			failureCase{operatingSystem, errorOf(syscall.ENETDOWN), true, true, sampler.ReasonNoRoute},
			failureCase{operatingSystem, errorOf(syscall.ENETUNREACH), true, true, sampler.ReasonNoRoute},
			failureCase{operatingSystem, errorOf(syscall.EADDRNOTAVAIL), true, true, sampler.ReasonNoRoute},
			failureCase{operatingSystem, errorOf(syscall.EHOSTUNREACH), false, false, sampler.ReasonNoRoute},
			failureCase{operatingSystem, errorOf(syscall.EHOSTUNREACH), false, true, sampler.ReasonNoRoute},
			failureCase{operatingSystem, errorOf(syscall.EHOSTUNREACH), true, true, sampler.ReasonNoAnswer},
			failureCase{operatingSystem, errorOf(syscall.EHOSTDOWN), true, true, sampler.ReasonNoAnswer},
		)
	}
	return append(cases,
		failureCase{"darwin", errorOf(syscall.EHOSTUNREACH), true, false, sampler.ReasonBlocked},
		failureCase{"linux", errorOf(syscall.EHOSTUNREACH), true, false, sampler.ReasonNoAnswer},
	)
}

func TestTheReasonOfAPingThatCannotBeSent(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useTunnel(t, false)
	errorOf := func(errno syscall.Errno) error {
		return sendError(&net.UDPAddr{IP: net.ParseIP(firstAddress)}, errno)
	}
	cases := systemErrorCases(errorOf)
	for _, operatingSystem := range []string{"darwin", "linux"} {
		cases = append(cases,
			failureCase{operatingSystem, errorOf(syscall.ENOBUFS), true, true, sampler.ReasonSendFailed},
			failureCase{operatingSystem, errorOf(syscall.EMSGSIZE), true, true, sampler.ReasonSendFailed},
			failureCase{operatingSystem, errors.New("unknown"), true, true, sampler.ReasonSendFailed},
		)
	}
	for _, testCase := range cases {
		useRoutes(t, testCase.hasRoute)
		got := sendFailure(testCase.operatingSystem, testCase.err, testCase.hasAnswered)
		if got.Reason != testCase.want {
			t.Errorf("%+v: got the reason %s", testCase, got.Reason)
		}
	}
}

func TestTheReasonOfAFailedCheck(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useTunnel(t, false)
	errorOf := func(errno syscall.Errno) error {
		return fmt.Errorf("connect to 192.0.2.1:80: %w", &net.OpError{
			Op:   "dial",
			Net:  "tcp",
			Addr: &net.TCPAddr{IP: net.ParseIP(firstAddress), Port: 80},
			Err:  os.NewSyscallError("connect", errno),
		})
	}
	timeout := &net.OpError{Op: "read", Net: "udp", Err: os.ErrDeadlineExceeded}
	lookupError := &net.DNSError{Err: "no such host", Name: "www.example.com", IsNotFound: true}
	cases := systemErrorCases(errorOf)
	for _, operatingSystem := range []string{"darwin", "linux"} {
		cases = append(cases,
			failureCase{operatingSystem, errorOf(syscall.ECONNREFUSED), true, true, sampler.ReasonRefused},
			failureCase{operatingSystem, errorOf(syscall.ETIMEDOUT), true, true, sampler.ReasonNoAnswer},
			failureCase{operatingSystem, fmt.Errorf("server 192.0.2.1:53 did not respond: %w", timeout), true, true, sampler.ReasonNoAnswer},
			failureCase{operatingSystem, &url.Error{Op: "Get", URL: "http://192.0.2.1/", Err: context.DeadlineExceeded}, true, true, sampler.ReasonNoAnswer},
			failureCase{operatingSystem, &url.Error{Op: "Get", URL: "http://www.example.com/", Err: &net.OpError{Op: "dial", Net: "tcp", Err: lookupError}}, true, true, sampler.ReasonNoAddress},
			failureCase{operatingSystem, &net.DNSError{Err: "i/o timeout", Name: "www.example.com", IsTimeout: true}, true, true, sampler.ReasonNoAddress},
			failureCase{operatingSystem, fmt.Errorf("measuring: %w", &wrongAnswerError{message: "wrong"}), true, true, sampler.ReasonWrongAnswer},
			failureCase{operatingSystem, errorOf(syscall.ECONNRESET), true, true, sampler.ReasonFailed},
			failureCase{operatingSystem, errors.New("unknown"), true, true, sampler.ReasonFailed},
		)
	}
	for _, testCase := range cases {
		useRoutes(t, testCase.hasRoute)
		got := checkFailure(testCase.operatingSystem, testCase.err, testCase.hasAnswered)
		if got.Reason != testCase.want {
			t.Errorf("%+v: got the reason %s", testCase, got.Reason)
		}
	}
}

func TestTheReasonOfASocketThatCannotBeOpened(t *testing.T) {
	for _, testCase := range []struct {
		err  error
		want sampler.Reason
	}{
		{fmt.Errorf("icmp: cannot open a raw socket (%w)", syscall.EPERM), sampler.ReasonBlocked},
		{errors.New("icmp: the App Sandbox denies raw sockets"), sampler.ReasonBlocked},
		{os.NewSyscallError("socket", syscall.EMFILE), sampler.ReasonBlocked},
		{os.NewSyscallError("bind", syscall.EADDRNOTAVAIL), sampler.ReasonNoRoute},
	} {
		if got := socketFailure(icmp.ListenOptions{}, testCase.err); got.Reason != testCase.want {
			t.Errorf("%v: got the reason %s, want %s", testCase.err, got.Reason, testCase.want)
		}
	}
}

func TestTheMessagesOfFailures(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useTunnel(t, false)
	useRoutes(t, true)
	router := &net.UDPAddr{IP: net.ParseIP(routerAddress)}
	refused := &net.OpError{
		Op:   "dial",
		Net:  "tcp",
		Addr: &net.TCPAddr{IP: net.ParseIP(routerAddress), Port: 80},
		Err:  syscall.EHOSTUNREACH,
	}
	missingSource := icmp.ListenOptions{SourceAddress: "192.0.2.77"}
	for _, testCase := range []struct {
		failure  sampler.Failure
		want     string
		wantHint string
	}{
		{sendFailure("darwin", sendError(router, syscall.EHOSTUNREACH), false), "cannot send an echo request: write udp 192.168.1.1:0: sendto: no route to host", localNetworkHint},
		{sendFailure("linux", sendError(router, syscall.EPERM), false), "cannot send an echo request: write udp 192.168.1.1:0: sendto: operation not permitted", firewallHint},
		{checkFailure("darwin", refused, false), "dial tcp 192.168.1.1:80: no route to host", localNetworkHint},
		{socketFailure(missingSource, syscall.EADDRNOTAVAIL), syscall.EADDRNOTAVAIL.Error(), "The source address 192.0.2.77 does not belong to a network interface of this computer"},
	} {
		if !strings.HasPrefix(testCase.failure.Message, testCase.want+". ") || !strings.Contains(testCase.failure.Message, testCase.wantHint) {
			t.Errorf("got the message %q, want %q with the hint %q", testCase.failure.Message, testCase.want, testCase.wantHint)
		}
	}
}

// The router responded before it lost its power, so neither a permission nor a firewall is the cause.
func TestTheMessageOfALostPingHasNoHint(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24")
	useTunnel(t, false)
	useRoutes(t, true)
	for _, address := range []string{routerAddress, firstAddress} {
		err := sendError(&net.UDPAddr{IP: net.ParseIP(address)}, syscall.EHOSTUNREACH)
		if got, want := sendFailure("darwin", err, true).Message, "cannot send an echo request: "+err.Error(); got != want {
			t.Errorf("got the message %q of a ping, want %q", got, want)
		}
		if got, want := checkFailure("darwin", err, true).Message, err.Error(); got != want {
			t.Errorf("got the message %q of a check, want %q", got, want)
		}
	}
}

func TestTheKindOfADestination(t *testing.T) {
	useLocalNetworks(t, "192.168.1.0/24", "2001:db8:1::/64")
	for address, want := range map[string]destinationKind{
		"127.0.0.1":     {place: destinationOnThisComputer, ipVersion: 4},
		"::1":           {place: destinationOnThisComputer, ipVersion: 6},
		"192.168.1.1":   {place: destinationOnLocalNetwork, ipVersion: 4},
		"169.254.10.1":  {place: destinationOnLocalNetwork, ipVersion: 4},
		"fe80::1":       {place: destinationOnLocalNetwork, ipVersion: 6},
		"2001:db8:1::5": {place: destinationOnLocalNetwork, ipVersion: 6},
		"192.168.2.1":   {place: destinationBeyondLocalNetwork, ipVersion: 4},
		"192.0.2.1":     {place: destinationBeyondLocalNetwork, ipVersion: 4},
		"2001:db8:2::5": {place: destinationBeyondLocalNetwork, ipVersion: 6},
	} {
		if got := destinationKindOf(net.IPAddr{IP: net.ParseIP(address)}); got != want {
			t.Errorf("the destination %s has the kind %+v, want %+v", address, got, want)
		}
	}
}
