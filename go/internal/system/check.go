package system

import (
	"context"
	"crypto/rand"
	"errors"
	"io"
	"math"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"deriba/internal/icmp"
	"deriba/internal/link"
	"deriba/internal/probe"
)

// Reachability contains the results of the connection checks. The checks take at most three seconds.
type Reachability struct {
	// Router is true if the router responds to a ping. The ping bypasses a VPN.
	Router bool
	// Internet is true if one of the hosts accepts a connection or if the test page is received, possibly
	// through the proxy of a company.
	Internet bool
	// InternetPastVPN is true if one of the hosts accepts a connection that bypasses the VPN.
	InternetPastVPN bool
	// Names is true if the computer can resolve a hostname.
	Names bool
	// NameServers is true if one of the DNS servers of the computer responds, even if the response is that the
	// name does not exist.
	NameServers bool
	// OtherNameServers is the same for public DNS servers.
	OtherNameServers bool
	// Proxies is false if an enabled proxy does not accept connections.
	Proxies bool
	// NeedsSignIn is true if the network requires a sign-in on a web page, as in a hotel.
	NeedsSignIn bool
	// BrokenIPv6 is true if the computer has an IPv6 route to the internet but the hosts do not respond.
	// Websites then load with a delay. It is false if the computer does not have IPv6.
	BrokenIPv6 bool
}

// Works returns true if websites can be opened.
func (reachability Reachability) Works() bool {
	return reachability.Internet && reachability.Names && reachability.Proxies && !reachability.NeedsSignIn
}

func (reachability Reachability) NothingAnswers() bool {
	return !reachability.Router && !reachability.Internet && !reachability.InternetPastVPN && !reachability.NameServers
}

// Checker checks the connection. Tests use a simulated computer instead.
type Checker interface {
	Check(ctx context.Context, settings Settings) Reachability
	// AnswersNames returns true if one of the DNS servers responds.
	AnswersNames(ctx context.Context, servers []string) bool
	// ProxiesAnswer returns true if all proxies accept connections.
	ProxiesAnswer(ctx context.Context, proxies []Proxy) bool
}

// PublicNameServers contains the DNS servers of Cloudflare and Quad9 that replace a broken one. The servers of
// Google are not used for reasons of privacy.
var PublicNameServers = []string{"1.1.1.1", "9.9.9.9"}

// formerNameServers contains the DNS servers that Deriba used until December 2026. The recorder can be updated
// while a repair with these servers is in effect.
var formerNameServers = []string{"1.1.1.1", "8.8.8.8"}

// AreFromDeriba returns true if a repair has set these DNS servers.
func AreFromDeriba(servers []string) bool {
	return slices.Equal(servers, PublicNameServers) || slices.Equal(servers, formerNameServers)
}

// IsPublicNameServer returns true for the DNS servers of Cloudflare, Quad9 and Google. Their addresses do not
// describe the network of the user.
func IsPublicNameServer(address string) bool {
	return slices.Contains(PublicNameServers, address) || slices.Contains(formerNameServers, address)
}

// Checks is the Checker that uses the real network.
type Checks struct {
	// Hosts contains addresses with ports. One of them must accept a connection.
	Hosts []string
	// HostsOverIPv6 contains the hosts for Reachability.BrokenIPv6.
	HostsOverIPv6 []string
	// Name is a hostname that always exists. Random subdomains of UnknownNameDomain never exist, which excludes
	// responses from a cache.
	Name              string
	UnknownNameDomain string
	// OtherNameServers contains the servers for Reachability.OtherNameServers.
	OtherNameServers []string
	// SignInAddress returns SignInText unless the network replaces the page with its own sign-in page.
	SignInAddress string
	SignInText    string
	// RouterOverIPv6 returns the address of the IPv6 router. It is used in networks without IPv4.
	RouterOverIPv6 func() (net.IPAddr, error)
	Timeout        time.Duration
}

// SignInAddress is the page with which macOS itself detects networks that require a sign-in.
const SignInAddress = "http://captive.apple.com/hotspot-detect.html"

// NewChecks returns the checks with hosts that Deriba also measures by default.
func NewChecks() Checks {
	return Checks{
		Hosts:             []string{"1.1.1.1:443", "8.8.8.8:443"},
		HostsOverIPv6:     []string{"[2606:4700:4700::1111]:443", "[2001:4860:4860::8888]:443"},
		Name:              "www.apple.com",
		UnknownNameDomain: "example.com",
		OtherNameServers:  PublicNameServers,
		SignInAddress:     SignInAddress,
		SignInText:        "<BODY>Success</BODY>",
		RouterOverIPv6:    func() (net.IPAddr, error) { return probe.DefaultGateway(6) },
		Timeout:           3 * time.Second,
	}
}

func (checks Checks) Check(ctx context.Context, settings Settings) Reachability {
	ctx, cancel := context.WithTimeout(ctx, checks.Timeout)
	defer cancel()
	device, err := net.InterfaceByName(settings.Device)
	if err != nil {
		device = nil
	}
	router, hosts := net.IPAddr{IP: net.ParseIP(settings.Router)}, checks.Hosts
	if !hasIPv4Router(router.IP) && checks.RouterOverIPv6 != nil {
		// The IPv6 hosts are not used in other networks. Otherwise, a broken VPN that supports only IPv4 would look
		// like an intact connection.
		overIPv6, err := checks.RouterOverIPv6()
		if err == nil {
			router, hosts = overIPv6, slices.Concat(checks.Hosts, checks.HostsOverIPv6)
		}
	}
	var result Reachability
	var page pageResult
	inParallel(
		func() { result.Router = answersPing(ctx, router, device) },
		func() { result.Internet = anyIsTrue(ctx, hosts, connects(nil)) },
		func() { result.InternetPastVPN = device != nil && anyIsTrue(ctx, hosts, connects(device)) },
		func() { result.Names = findsName(ctx, checks.Name) },
		func() { result.NameServers = anyIsTrue(ctx, settings.NameServers, checks.serverAnswers) },
		func() { result.OtherNameServers = anyIsTrue(ctx, checks.OtherNameServers, checks.serverAnswers) },
		func() { result.Proxies = proxiesAnswer(ctx, settings.Proxies) },
		func() { page = checks.fetchPage(ctx, settings.Proxies) },
		func() { result.BrokenIPv6 = isBroken(ctx, checks.HostsOverIPv6) },
	)
	result.NeedsSignIn = page == otherPage
	result.Internet = result.Internet || page == expectedPage
	result.BrokenIPv6 = result.BrokenIPv6 && result.Internet
	return result
}

// hasIPv4Router returns false for a missing address and for 192.0.0.1, the internal router of macOS that
// translates IPv4 in networks without it (RFC 7335).
func hasIPv4Router(ip net.IP) bool {
	return ip.To4() != nil && !ip.Equal(net.IPv4(192, 0, 0, 1))
}

func (checks Checks) AnswersNames(ctx context.Context, servers []string) bool {
	ctx, cancel := context.WithTimeout(ctx, checks.Timeout)
	defer cancel()
	return anyIsTrue(ctx, servers, checks.serverAnswers)
}

func (checks Checks) ProxiesAnswer(ctx context.Context, proxies []Proxy) bool {
	ctx, cancel := context.WithTimeout(ctx, checks.Timeout)
	defer cancel()
	return proxiesAnswer(ctx, proxies)
}

// anyIsTrue checks all values concurrently and returns after the first success.
func anyIsTrue(ctx context.Context, values []string, check func(context.Context, string) bool) bool {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	results := make(chan bool, len(values))
	for _, value := range values {
		go func() { results <- check(ctx, value) }()
	}
	for range values {
		if <-results {
			return true
		}
	}
	return false
}

func connects(device *net.Interface) func(context.Context, string) bool {
	return func(ctx context.Context, address string) bool {
		var dialer net.Dialer
		if device != nil {
			dialer.Control = bindTo(device)
		}
		connection, err := dialer.DialContext(ctx, "tcp", address)
		if err != nil {
			return false
		}
		_ = connection.Close()
		return true
	}
}

// isBroken returns true if packets are sent to the hosts but none of them responds. Without a route, the
// system rejects the connection immediately, and the result is false.
func isBroken(ctx context.Context, hosts []string) bool {
	if len(hosts) == 0 {
		return false
	}
	return !anyIsTrue(ctx, hosts, func(ctx context.Context, address string) bool {
		var dialer net.Dialer
		connection, err := dialer.DialContext(ctx, "tcp", address)
		if err == nil {
			_ = connection.Close()
			return true
		}
		return !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, os.ErrDeadlineExceeded) && !errors.Is(err, syscall.ETIMEDOUT)
	})
}

func bindTo(device *net.Interface) func(string, string, syscall.RawConn) error {
	return func(network string, _ string, connection syscall.RawConn) error {
		ipVersion := 4
		if strings.HasSuffix(network, "6") {
			ipVersion = 6
		}
		var bindErr error
		err := connection.Control(func(fileDescriptor uintptr) {
			bindErr = icmp.BindToInterface(fileDescriptor, ipVersion, device)
		})
		return errors.Join(err, bindErr)
	}
}

func findsName(ctx context.Context, name string) bool {
	addresses, err := net.DefaultResolver.LookupHost(ctx, name)
	return err == nil && len(addresses) > 0
}

// serverAnswers queries a DNS server for a random name that does not exist. A response that the name does not
// exist shows that the server can reach other DNS servers.
func (checks Checks) serverAnswers(ctx context.Context, server string) bool {
	address := server
	if _, err := netip.ParseAddr(server); err == nil {
		address = net.JoinHostPort(server, "53")
	}
	resolver := &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network string, _ string) (net.Conn, error) {
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, address)
		},
	}
	name := strings.ToLower(rand.Text()[:12]) + "." + checks.UnknownNameDomain + "."
	_, err := resolver.LookupHost(ctx, name)
	var problem *net.DNSError
	return err == nil || errors.As(err, &problem) && problem.IsNotFound
}

func proxiesAnswer(ctx context.Context, proxies []Proxy) bool {
	for _, proxy := range proxies {
		if proxy.Host == "" || proxy.Port == 0 {
			continue
		}
		if !connects(nil)(ctx, net.JoinHostPort(proxy.Host, strconv.Itoa(proxy.Port))) {
			return false
		}
	}
	return true
}

// largestSignInPageBytes is the number of bytes of the page that are compared.
const largestSignInPageBytes = 4096

type pageResult int

const (
	noPage pageResult = iota
	expectedPage
	// otherPage is a page that the network sent instead of the expected one.
	otherPage
)

// fetchPage requests SignInAddress to detect networks that require a sign-in.
func (checks Checks) fetchPage(ctx context.Context, proxies []Proxy) pageResult {
	transport := &http.Transport{DisableKeepAlives: true}
	index := slices.IndexFunc(proxies, func(proxy Proxy) bool { return proxy.Kind == ProxyWeb && proxy.Host != "" })
	if index >= 0 {
		address := net.JoinHostPort(proxies[index].Host, strconv.Itoa(proxies[index].Port))
		transport.Proxy = http.ProxyURL(&url.URL{Scheme: "http", Host: address})
	}
	client := &http.Client{
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, checks.SignInAddress, nil)
	if err != nil {
		return noPage
	}
	response, err := client.Do(request)
	if err != nil {
		return noPage
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 300 && response.StatusCode < 400:
		location, err := url.Parse(response.Header.Get("Location"))
		if err != nil || location.Host == "" || location.Host == request.URL.Host {
			return noPage
		}
		return otherPage
	case response.StatusCode == http.StatusNetworkAuthenticationRequired:
		return otherPage
	case response.StatusCode != http.StatusOK:
		return noPage
	}
	page, err := io.ReadAll(io.LimitReader(response.Body, largestSignInPageBytes))
	if err != nil {
		return noPage
	}
	if strings.Contains(string(page), checks.SignInText) {
		return expectedPage
	}
	return otherPage
}

// The router is pinged several times, because a single ping can be lost.
const (
	pingsOfRouter       = 3
	timeBetweenPings    = 300 * time.Millisecond
	largestReplyBytes   = 1500
	pingPayloadOfChecks = "deriba"
	defaultPingPatience = time.Second
)

func answersPing(ctx context.Context, address net.IPAddr, device *net.Interface) bool {
	if address.IP == nil {
		return false
	}
	ipVersion := 4
	if address.IP.To4() == nil {
		ipVersion = 6
	}
	socket, err := icmp.Listen(icmp.ListenOptions{IPVersion: ipVersion, Interface: device})
	if err != nil {
		return false
	}
	answered := make(chan struct{})
	go func() {
		buffer := make([]byte, largestReplyBytes)
		for {
			reply, err := socket.ReceiveReply(buffer)
			if err != nil {
				return
			}
			if reply.From.Equal(address.IP) {
				close(answered)
				return
			}
		}
	}()
	defer socket.Close()
	for number := range uint16(pingsOfRouter) {
		// The error is ignored, because the next ping may succeed.
		_ = socket.SendEchoRequest(address, number, []byte(pingPayloadOfChecks))
		patience := timeBetweenPings
		if number == pingsOfRouter-1 {
			patience = defaultPingPatience
		}
		select {
		case <-answered:
			return true
		case <-ctx.Done():
			return false
		case <-time.After(patience):
		}
	}
	return false
}

// ReceivedBytes returns the number of bytes that the interface receives within duration. The result is NaN if
// the counters are unavailable.
func ReceivedBytes(ctx context.Context, device string, duration time.Duration) float64 {
	earlier, err := link.ReadCounters(device)
	if err != nil {
		return math.NaN()
	}
	select {
	case <-ctx.Done():
		return math.NaN()
	case <-time.After(duration):
	}
	later, err := link.ReadCounters(device)
	if err != nil {
		return math.NaN()
	}
	return link.TrafficBetween(earlier, later).ReceivedBytes
}
