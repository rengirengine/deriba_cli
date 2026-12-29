package system

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestFetchPage(t *testing.T) {
	tests := map[string]struct {
		handler http.HandlerFunc
		want    pageResult
	}{
		"the page of Apple": {func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write([]byte("<HTML><HEAD><TITLE>Success</TITLE></HEAD><BODY>Success</BODY></HTML>"))
		}, expectedPage},
		"the page of a hotel": {func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write([]byte("<html>Welcome! Room number?</html>"))
		}, otherPage},
		"the page of a hotel with a script": {func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write([]byte("<html><script>function onLoginSuccess() {}</script>Success is one login away</html>"))
		}, otherPage},
		"a redirect to a hotel": {func(writer http.ResponseWriter, request *http.Request) {
			http.Redirect(writer, request, "http://login.example.com/", http.StatusFound)
		}, otherPage},
		"an error of the server": {func(writer http.ResponseWriter, _ *http.Request) {
			writer.WriteHeader(http.StatusBadGateway)
		}, noPage},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(test.handler)
			defer server.Close()
			checks := Checks{SignInAddress: server.URL, SignInText: NewChecks().SignInText}
			if got := checks.fetchPage(t.Context(), nil); got != test.want {
				t.Errorf("got %v, want %v", got, test.want)
			}
		})
	}
	if got := (Checks{SignInAddress: "http://127.0.0.1:1/"}).fetchPage(t.Context(), nil); got != noPage {
		t.Errorf("got %v for a server that is not responding, want no page", got)
	}
	proxy := httptest.NewServer(tests["the page of Apple"].handler)
	defer proxy.Close()
	host, port := hostOfAddress(proxy.URL + "/")
	checks := Checks{SignInAddress: "http://captive.invalid/", SignInText: NewChecks().SignInText}
	if got := checks.fetchPage(t.Context(), []Proxy{{Kind: ProxyWeb, Host: host, Port: port}}); got != expectedPage {
		t.Errorf("got %v through a proxy, want the expected page", got)
	}
}

func TestConnections(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().String()
	loopback, err := net.InterfaceByIndex(1)
	if err != nil {
		t.Fatal(err)
	}
	if !anyIsTrue(t.Context(), []string{"127.0.0.1:1", address}, connects(nil)) {
		t.Error("one of two hosts accepts connections, but the check failed")
	}
	if !connects(loopback)(t.Context(), address) {
		t.Error("the connection over the loopback interface failed")
	}
	if anyIsTrue(t.Context(), []string{"127.0.0.1:1"}, connects(nil)) || anyIsTrue(t.Context(), nil, connects(nil)) {
		t.Error("a closed port and an empty list must not count as answers")
	}
	port := listener.Addr().(*net.TCPAddr).Port
	working := Proxy{Kind: ProxyWeb, Host: "127.0.0.1", Port: port}
	broken := Proxy{Kind: ProxyWeb, Host: "127.0.0.1", Port: 1}
	if !proxiesAnswer(t.Context(), []Proxy{working}) || proxiesAnswer(t.Context(), []Proxy{working, broken}) {
		t.Error("only the proxy with a closed port is broken")
	}
}

func TestIsBroken(t *testing.T) {
	expired, cancel := context.WithTimeout(t.Context(), time.Nanosecond)
	defer cancel()
	<-expired.Done()
	if !isBroken(expired, []string{"[2001:db8::1]:443"}) {
		t.Error("a host that is not responding in time is broken")
	}
	if isBroken(t.Context(), []string{"127.0.0.1:1"}) || isBroken(t.Context(), nil) {
		t.Error("a connection that the system refuses at once is not broken")
	}
}

func TestAnswersPing(t *testing.T) {
	started := time.Now()
	if !answersPing(t.Context(), net.IPAddr{IP: net.IPv4(127, 0, 0, 1)}, nil) {
		t.Skip("this computer does not permit pings to itself")
	}
	if time.Since(started) > time.Second {
		t.Error("the check waited although the answer was there")
	}
	if answersPing(t.Context(), net.IPAddr{}, nil) {
		t.Error("a computer without a router cannot have an answer of the router")
	}
}

func TestReachability(t *testing.T) {
	if !(Reachability{Internet: true, Names: true, Proxies: true}).Works() {
		t.Error("the internet works although the router ignores pings")
	}
	if !(Reachability{Proxies: true}).NothingAnswers() || (Reachability{Router: true}).NothingAnswers() {
		t.Error("nothing answers only if the router is silent too")
	}
}

func TestANetworkWithoutIPv4(t *testing.T) {
	listener, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("this computer does not support IPv6")
	}
	defer listener.Close()
	checks := Checks{
		HostsOverIPv6:  []string{listener.Addr().String()},
		RouterOverIPv6: func() (net.IPAddr, error) { return net.IPAddr{IP: net.IPv6loopback}, nil },
		Timeout:        2 * time.Second,
	}
	if result := checks.Check(t.Context(), Settings{}); !result.Internet {
		t.Errorf("the connection over IPv6 does not count: %+v", result)
	}
	if result := checks.Check(t.Context(), Settings{Router: "192.0.0.1"}); !result.Internet {
		t.Errorf("the internal router of macOS hides the connection over IPv6: %+v", result)
	}
	if result := checks.Check(t.Context(), Settings{Router: "127.0.0.1"}); result.Internet {
		t.Errorf("a connection over IPv6 hides that IPv4 is not working: %+v", result)
	}
}
