package probe

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"deriba/internal/sampler"
)

// A status below 500, such as 404, shows that the server is responding.
func TestCurlCountsServerErrorsAsLost(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		status, _ := strconv.Atoi(strings.TrimPrefix(request.URL.Path, "/"))
		writer.WriteHeader(status)
	}))
	defer server.Close()
	host := server.Listener.Addr().String()
	for _, testCase := range []struct {
		status      int
		wantOutcome sampler.Outcome
	}{
		{http.StatusOK, sampler.OutcomeAnswered},
		{http.StatusNotFound, sampler.OutcomeAnswered},
		{499, sampler.OutcomeAnswered},
		{http.StatusInternalServerError, sampler.OutcomeLost},
		{http.StatusServiceUnavailable, sampler.OutcomeLost},
	} {
		status := strconv.Itoa(testCase.status)
		measurement := run(t, MeasurementRequest{
			ProbeType:     "Curl",
			PingCount:     1,
			ProbeSettings: Settings{"urlformat": "http://%host%/" + status},
			Targets:       []Target{{Identifier: "a", Host: host}},
		})
		ping := measurement.Targets[0].Pings[0]
		if ping.Outcome != testCase.wantOutcome {
			t.Errorf("HTTP %s: the ping is %s, want %s", status, ping.Outcome, testCase.wantOutcome)
		}
		want := "the server responded with the HTTP status " + status + " to the request for http://" + host + "/" + status
		if testCase.wantOutcome == sampler.OutcomeLost && !strings.Contains(ping.Message, want) {
			t.Errorf("HTTP %s: the message is %q, want %q", status, ping.Message, want)
		}
	}
}

// The ping log stores the messages, and a URL can contain a password or a token.
func TestTheMessagesOfAPageDoNotContainItsSecrets(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		writer.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer server.Close()
	settings := Settings{"urlformat": "http://user:SECRET@%host%/health?token=SECRET"}
	observations := measureLimitedPlan(t, planOf("Curl",
		limitedTarget("busy", strings.TrimPrefix(server.URL, "http://"), settings),
		limitedTarget("closed", "127.0.0.1:"+closedPort(t), settings),
	))
	for _, identifier := range []string{"busy", "closed"} {
		message := pingsTo(observations, identifier, 0)[0].Message
		if strings.Contains(message, "SECRET") || !strings.Contains(message, "/health") {
			t.Errorf("the message of %s is %q, want the URL without its secrets", identifier, message)
		}
	}
}

// Go's HTTP client cannot resolve _gateway, so the URL must contain the address of the gateway.
func TestCurlFetchesThePageOfTheGateway(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Write([]byte("host " + request.Host))
	}))
	defer server.Close()
	useGateways(t, func(int) (net.IPAddr, error) { return net.IPAddr{IP: net.ParseIP("127.0.0.1")}, nil })
	port := portOf(server.Listener.Addr())
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Curl",
		PingCount:     1,
		ProbeSettings: Settings{"urlformat": "http://%host%:" + port + "/", "expect": "host 127.0.0.1:" + port},
		Targets:       []Target{{Identifier: "Gateway", Host: GatewayHost}},
	})
	requireAllAnswered(t, measurement.Targets[0], time.Second)
}

// `deriba live` starts each check without a known NAT64 prefix. The time of the check must not include the
// discovery.
func TestFetchURLDiscoversTheNAT64PrefixBeforeTiming(t *testing.T) {
	skipWithoutIPv6Loopback(t)
	listener, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("cannot listen on ::1: %v", err)
	}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {}))
	server.Listener = listener
	server.Start()
	defer server.Close()
	const discoveryTime = 500 * time.Millisecond
	network := fakeNetwork(false, true, loopbackPrefix, nil)
	findPrefix := network.findNAT64Prefix
	network.findNAT64Prefix = func(ctx context.Context) (netip.Prefix, error) {
		time.Sleep(discoveryTime)
		return findPrefix(ctx)
	}
	settings, err := readCurlRequestSettings(nil)
	if err != nil {
		t.Fatal(err)
	}
	roundTripTime, err := fetchURL(context.Background(), network, "http://0.0.0.1:"+portOf(listener.Addr())+"/", settings)
	if err != nil || roundTripTime >= discoveryTime {
		t.Errorf("the page took %v (%v), want less than the discovery", roundTripTime, err)
	}
}

func TestTheDiscoveryOfTheNAT64PrefixEndsAtItsTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		network := fakeNetwork(false, true, "", nil)
		network.findNAT64Prefix = func(ctx context.Context) (netip.Prefix, error) {
			<-ctx.Done()
			return netip.Prefix{}, ctx.Err()
		}
		startedAt := time.Now()
		_, err := network.nat64Prefix(context.Background())
		if duration := time.Since(startedAt); err == nil || duration != hostResolutionTimeout {
			t.Errorf("the discovery ended after %v with the error %v, want an error after %v", duration, err, hostResolutionTimeout)
		}
	})
}

func TestHTTPMeasuresTheWholeResponse(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/slow-body":
			w.Write([]byte("first half "))
			w.(http.Flusher).Flush()
			time.Sleep(60 * time.Millisecond)
			w.Write([]byte("hello world"))
		case "/redirect":
			http.Redirect(w, r, "/slow-body", http.StatusFound)
		case "/hang":
			<-r.Context().Done()
		default:
			w.Write([]byte("hello"))
		}
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Curl",
		PingCount:     2,
		ProbeSettings: Settings{"timeout": "1"},
		Targets: []Target{
			{Identifier: "Body", Host: host, Settings: Settings{"urlformat": "http://%host%/slow-body", "expect": "hello world"}},
			{Identifier: "Missing", Host: host, Settings: Settings{"expect": "goodbye"}},
			{Identifier: "Hang", Host: host, Settings: Settings{"urlformat": "http://%host%/hang", "timeout": "0.2"}},
			{Identifier: "NoFollow", Host: host, Settings: Settings{"urlformat": "http://%host%/redirect", "expect": "hello world"}},
			{Identifier: "Follow", Host: host, Settings: Settings{"urlformat": "http://%host%/redirect", "expect": "hello world", "follow_redirects": "yes"}},
		},
	})
	requireAllAnswered(t, measurement.Targets[0], 900*time.Millisecond)
	for _, ping := range measurement.Targets[0].Pings {
		if ping.RoundTripTime < 55*time.Millisecond {
			t.Fatalf("measured %v, but the body takes 60 ms to arrive", ping.RoundTripTime)
		}
	}
	requireNoneAnswered(t, measurement.Targets[1])
	requireMessage(t, measurement.Targets[1], "goodbye")
	requireNoneAnswered(t, measurement.Targets[2])
	requireNoneAnswered(t, measurement.Targets[3])
	requireAllAnswered(t, measurement.Targets[4], 900*time.Millisecond)
}

// The probe must read long bodies completely, both for the time and to find the expected text at the end.
func TestHTTPReadsBodiesOfAnyLength(t *testing.T) {
	chunk := bytes.Repeat([]byte("x"), 1<<20)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for range 20 {
			w.Write(chunk)
		}
		w.(http.Flusher).Flush()
		time.Sleep(60 * time.Millisecond)
		// The expected text spans two writes.
		w.Write([]byte("the e"))
		w.(http.Flusher).Flush()
		w.Write([]byte("nd"))
	}))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "http://")
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Curl",
		PingCount:     1,
		ProbeSettings: Settings{"timeout": "5"},
		Targets: []Target{
			{Identifier: "Long", Host: host, Settings: Settings{"expect": "the end"}},
			{Identifier: "Missing", Host: host, Settings: Settings{"expect": "goodbye"}},
		},
	})
	requireAllAnswered(t, measurement.Targets[0], 4900*time.Millisecond)
	if roundTripTime := measurement.Targets[0].Pings[0].RoundTripTime; roundTripTime < 55*time.Millisecond {
		t.Fatalf("measured %v, but the end of the body takes 60 ms to arrive", roundTripTime)
	}
	requireNoneAnswered(t, measurement.Targets[1])
}

func TestHTTPSCertificateChecking(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("secure")) }))
	defer server.Close()
	host := strings.TrimPrefix(server.URL, "https://")
	measurement := run(t, MeasurementRequest{
		ProbeType:     "Curl",
		PingCount:     1,
		ProbeSettings: Settings{"urlformat": "https://%host%/", "timeout": "1"},
		Targets: []Target{
			{Identifier: "Strict", Host: host},
			{Identifier: "Insecure", Host: host, Settings: Settings{"insecure_ssl": "yes"}},
		},
	})
	requireNoneAnswered(t, measurement.Targets[0])
	requireMessage(t, measurement.Targets[0], "certificate")
	requireAllAnswered(t, measurement.Targets[1], 900*time.Millisecond)
}

func TestHTTPURLFormatBracketsIPv6Hosts(t *testing.T) {
	if got := expandURLFormat("http://%host%:8080/x", "2001:db8::1"); got != "http://[2001:db8::1]:8080/x" {
		t.Fatalf("got %q", got)
	}
	if got := expandURLFormat("https://%host%/", "example.org"); got != "https://example.org/" {
		t.Fatalf("got %q", got)
	}
}

func TestCurlSendsItsUserAgent(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Write([]byte("agent " + request.UserAgent()))
	}))
	defer server.Close()
	host := server.Listener.Addr().String()
	measurement := run(t, MeasurementRequest{ProbeType: "Curl", PingCount: 1, Targets: []Target{
		{Identifier: "Default", Host: host, Settings: Settings{"expect": "agent deriba"}},
		{Identifier: "Other", Host: host, Settings: Settings{"expect": "agent Mozilla/5.0", "agent": "Mozilla/5.0"}},
	}})
	for _, target := range measurement.Targets {
		requireAllAnswered(t, target, time.Second)
	}
}
