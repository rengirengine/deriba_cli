package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"deriba/internal/paths"
	"deriba/internal/repair"
	"deriba/internal/system"
	"deriba/internal/system/fakemac"
)

// connectToMCP returns a function that calls a tool of `deriba mcp` through an MCP client.
func connectToMCP(t *testing.T, home string) func(name string, arguments map[string]any) (text string, isError bool) {
	t.Helper()
	environment := func(name string) string { return map[string]string{"HOME": home}[name] }
	invocation := &invocation{environment: environment, stdout: io.Discard, stderr: io.Discard, paths: paths.Resolve(environment, home, "")}
	ofServer, ofClient := mcp.NewInMemoryTransports()
	server, err := newMCPServer(invocation).Connect(t.Context(), ofServer, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Close() })
	client, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), ofClient, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return func(name string, arguments map[string]any) (string, bool) {
		result, err := client.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: arguments})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return result.Content[0].(*mcp.TextContent).Text, result.IsError
	}
}

func TestTheClaudeAppCanReadButNotRepair(t *testing.T) {
	mac := &fakemac.Mac{IsStuck: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	oldOpen := openApp
	t.Cleanup(func() { openApp = oldOpen })
	opened := 0
	openApp = func(context.Context) error {
		opened++
		return nil
	}
	call := connectToMCP(t, t.TempDir())
	text, _ := call("get_card", map[string]any{})
	requireContains(t, text, "Your Mac cannot reach the router over Wi-Fi.", `"repair":"restart_wifi"`, "[address 1]")
	if strings.Contains(text, "192.168.1.1") {
		t.Errorf("the card contains an address: %s", text)
	}
	text, _ = call("show_repair", map[string]any{})
	requireContains(t, text, "Restart Wi-Fi", "The user must give permission there.")
	if opened != 1 {
		t.Errorf("the app was opened %d times", opened)
	}
	text, _ = call("write_report", map[string]any{})
	requireContains(t, text, "Deriba could not create the report for your internet provider.")
	for _, wrong := range []struct {
		tool      string
		arguments map[string]any
	}{
		{"look_at_time", map[string]any{"from": "2024-01-01T00:00", "to": "2024-02-01T00:00"}},
		{"list_problems", map[string]any{"days": 400}},
		// There are no measurements, so an empty list would be misleading.
		{"list_problems", map[string]any{"days": 3}},
	} {
		if text, isError := call(wrong.tool, wrong.arguments); !isError {
			t.Errorf("%s accepts %v: %s", wrong.tool, wrong.arguments, text)
		}
	}
	if len(mac.ChangeCommands()) != 0 {
		t.Errorf("the Claude app changed the computer: %q", mac.ChangeCommands())
	}
}

func TestTheClaudeAppFindsTheRouterThatLosesPackets(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	oldLookup := lookupRouterName
	t.Cleanup(func() { lookupRouterName = oldLookup })
	lookupRouterName = func(_ context.Context, address string) ([]string, error) {
		if address == "198.51.100.7" {
			return []string{"ber01.provider.example."}, nil
		}
		return nil, errors.New("no name")
	}
	start := startOfMeasurements()
	hour := minutesAfter(start, 0, 60)
	computer := computerWithRoute(start, answersAfter(14).losingIn(hour, 4),
		testRouter{address: "192.168.1.1", ping: answersAfter(2)},
		testRouter{address: "198.51.100.7", ping: answersAfter(9).losingIn(hour, 4)},
	)
	call := connectToMCP(t, computer.install(t))
	window := map[string]any{"from": start.Format(timeOfTools), "to": start.Add(time.Hour).Format(timeOfTools)}
	text, isError := call("list_hops", window)
	if isError {
		t.Fatal(text)
	}
	requireContains(t, text, `"loss_starts_at_hop_number":2`, "[router 1]", "[address 1]")
	for _, secret := range []string{"192.168.1.1", "198.51.100.7", "provider.example", "192.0.2.1", dataDirectoryIn("")} {
		if strings.Contains(text, secret) {
			t.Errorf("Claude learns %s: %s", secret, text)
		}
	}
	earlier := map[string]any{"from": start.Add(-2 * time.Hour).Format(timeOfTools), "to": start.Add(-time.Hour).Format(timeOfTools)}
	if text, isError = call("list_hops", earlier); !isError {
		t.Errorf("there is a route before the first measurement: %s", text)
	}
}

// countingChecker counts the checks of the connection.
type countingChecker struct {
	*fakemac.Mac
	count *int
}

func (checker countingChecker) Check(ctx context.Context, settings system.Settings) system.Reachability {
	*checker.count++
	return checker.Mac.Check(ctx, settings)
}

func TestAPlaceholderIsTheSameInAllAnswers(t *testing.T) {
	mac := &fakemac.Mac{ProviderIsDown: true}
	useFakeMac(t, mac, repair.PermissionOfAdministrator)
	checks, newEngine := 0, newRepairEngine
	newRepairEngine = func(invocation *invocation, directory string) *repair.Engine {
		engine := newEngine(invocation, directory)
		engine.Checker = countingChecker{mac, &checks}
		return engine
	}
	start := startOfMeasurements()
	computer := computerWithRoute(start, answersAfter(14),
		testRouter{address: "198.51.100.7", ping: answersAfter(2)}, testRouter{address: "192.168.1.1", ping: answersAfter(9)})
	call := connectToMCP(t, computer.install(t))
	hops, isError := call("list_hops", map[string]any{"from": start.Format(timeOfTools), "to": start.Add(time.Hour).Format(timeOfTools)})
	if isError || checks > 0 {
		t.Fatalf("%d checks for the routers of the past: %s", checks, hops)
	}
	router := regexp.MustCompile(`"hop_number":2.*?(\[address \d+\])`).FindStringSubmatch(hops)
	if router == nil {
		t.Fatalf("the second hop has no address: %s", hops)
	}
	text, _ := call("get_card", map[string]any{})
	requireContains(t, text, "The router "+router[1]+" responds to pings.")
}

// answerOfWebsite responds to all HTTP requests with this status.
type answerOfWebsite int

func (status answerOfWebsite) RoundTrip(request *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: int(status), Body: http.NoBody, Request: request}, nil
}

func TestTheClaudeAppOpensAWebsite(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	oldClient := clientOfWebsites
	t.Cleanup(func() { clientOfWebsites = oldClient })
	clientOfWebsites = &http.Client{Transport: answerOfWebsite(http.StatusBadGateway)}
	call := connectToMCP(t, t.TempDir())
	text, isError := call("check_website", map[string]any{"host": "GitHub.com"})
	if isError || !strings.Contains(text, "github.com responded with status 502") {
		t.Errorf("got %q", text)
	}
	for _, host := range []string{"127.0.0.1", "localhost", "github.com/secret", "github.com:22", strings.Repeat("secret", 10) + ".example"} {
		if text, isError = call("check_website", map[string]any{"host": host}); !isError {
			t.Errorf("%s was opened: %s", host, text)
		}
	}
}

// redirectOfWebsite sends all requests to another address and stores the requested addresses.
type redirectOfWebsite struct{ requested []string }

func (redirect *redirectOfWebsite) RoundTrip(request *http.Request) (*http.Response, error) {
	redirect.requested = append(redirect.requested, request.URL.String())
	header := http.Header{"Location": {"http://192.168.1.1/restart"}}
	return &http.Response{StatusCode: http.StatusFound, Header: header, Body: http.NoBody, Request: request}, nil
}

// An LLM can choose only names of websites, so a website must not lead this Mac to another address.
func TestAWebsiteCannotRedirectTheMacToItsRouter(t *testing.T) {
	oldTransport := clientOfWebsites.Transport
	t.Cleanup(func() { clientOfWebsites.Transport = oldTransport })
	redirect := &redirectOfWebsite{}
	clientOfWebsites.Transport = redirect
	text, err := openWebsite(t.Context(), "example.com")
	if err != nil || !strings.HasPrefix(text, "example.com responded with status 302") {
		t.Errorf("got %q (%v)", text, err)
	}
	if want := []string{"https://example.com/"}; !slices.Equal(redirect.requested, want) {
		t.Errorf("the Mac requested %q, want %q", redirect.requested, want)
	}
}

// clientOfMCP sends one message and closes the connection after the response.
type clientOfMCP struct {
	message io.Reader
	answer  bytes.Buffer
	hasRead chan struct{}
}

func (client *clientOfMCP) Read(buffer []byte) (int, error) {
	count, err := client.message.Read(buffer)
	if count > 0 {
		return count, nil
	}
	select {
	case <-client.hasRead:
	case <-time.After(10 * time.Second):
	}
	return 0, err
}

func (client *clientOfMCP) Write(content []byte) (int, error) {
	defer func() {
		if bytes.Contains(client.answer.Bytes(), []byte("\n")) {
			close(client.hasRead)
		}
	}()
	return client.answer.Write(content)
}

func TestMCPSpeaksOverStandardOutput(t *testing.T) {
	useFakeMac(t, &fakemac.Mac{}, repair.PermissionOfAdministrator)
	client := &clientOfMCP{hasRead: make(chan struct{}), message: strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}` + "\n")}
	environment := map[string]string{"HOME": t.TempDir()}
	var stderr bytes.Buffer
	exitCode := run([]string{"mcp"}, func(name string) string { return environment[name] }, client, client, &stderr)
	if exitCode != exitSuccess || stderr.Len() > 0 {
		t.Errorf("exit code %d: %s", exitCode, stderr.String())
	}
	requireContains(t, client.answer.String(), `"serverInfo"`, `"name":"deriba"`)
}

// failureOfWebsite responds to all HTTP requests with this error.
type failureOfWebsite struct{ err error }

func (failure failureOfWebsite) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, failure.err
}

func TestTheReasonWhyAWebsiteDoesNotOpen(t *testing.T) {
	oldClient := clientOfWebsites
	t.Cleanup(func() { clientOfWebsites = oldClient })
	for want, err := range map[string]error{
		"did not respond within 0.0 seconds.":                           context.DeadlineExceeded,
		"This Mac did not find an IP address for the name example.com.": &net.DNSError{Err: "no such host", Name: "example.com", Server: "192.168.1.1:53", IsNotFound: true},
		"The certificate of example.com is not valid.":                  &tls.CertificateVerificationError{Err: x509.UnknownAuthorityError{}},
		"example.com refused the connection.":                           &net.OpError{Op: "dial", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)},
		"This Mac could not reach example.com.":                         errors.New("a text that the server chose"),
	} {
		clientOfWebsites = &http.Client{Transport: failureOfWebsite{err}}
		text, openErr := openWebsite(t.Context(), "example.com")
		if openErr != nil || !strings.HasSuffix(text, want) {
			t.Errorf("after the error %v, the tool returns %q (%v), want %q", err, text, openErr, want)
		}
	}
}
