package probe

// The Curl probe fetches the URL with Go's HTTP client. It does not run the curl program.

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
)

// bodyBufferBytes limits the memory for long bodies. The probe reads the whole body, as curl does, but in
// pieces of this size.
const bodyBufferBytes = 64 << 10

func curlProbeType() probeType {
	return probeType{
		description: TypeDescription{
			Type:    "Curl",
			Summary: "Measures the time to load a web page, including the name resolution, the connection, the TLS handshake and the transfer of the whole page. Responses with an HTTP status of 500 or higher count as lost pings.",
			Settings: []SettingDescription{
				checkTimeoutDescription("10"),
				{Name: "urlformat", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "http://%host%/", Meaning: "URL of the web page, in which Deriba replaces %host% with the host of the target."},
				{Name: "expect", SettableOnTarget: true, DefaultValue: "", Meaning: "Text that the web page must contain. Responses without this text count as lost pings."},
				{Name: "follow_redirects", SettableOnTarget: true, selectsMeasurement: true, DefaultValue: "no", Meaning: "Write yes to follow HTTP redirects, in which case the measured time includes all requests."},
				{Name: "insecure_ssl", SettableOnTarget: true, DefaultValue: "no", Meaning: "Write yes to accept invalid TLS certificates."},
				{Name: "agent", SettableOnTarget: true, DefaultValue: "deriba", Meaning: "User-Agent header of the requests."},
			},
			DefaultInterval: time.Minute,
		},
		method:     "Deriba loaded the web page over a new connection for each ping.",
		readTarget: readCurlTarget,
	}
}

func readCurlTarget(settings Settings, host string) (*samplingTarget, error) {
	timeout, err := settings.timeout(10, 600)
	if err != nil {
		return nil, err
	}
	requestSettings, err := readCurlRequestSettings(settings)
	if err != nil {
		return nil, err
	}
	target := &samplingTarget{
		lookupHost: serverHostOf(expandURLFormat(requestSettings.urlFormat, host), host),
		timeout:    timeout,
		check: func(ctx context.Context, address net.IPAddr, network *networkFacts) (time.Duration, string, error) {
			return timeWebPage(ctx, network, requestSettings.pageURL(host, address), requestSettings)
		},
	}
	return target, nil
}

type curlRequestSettings struct {
	urlFormat       string
	expectedText    string
	followRedirects bool
	insecureSSL     bool
	userAgent       string
}

func readCurlRequestSettings(settings Settings) (curlRequestSettings, error) {
	urlFormat := settings.text("urlformat", "http://%host%/")
	isHTTPURL := strings.HasPrefix(urlFormat, "http://") || strings.HasPrefix(urlFormat, "https://")
	if !isHTTPURL {
		return curlRequestSettings{}, newSettingError("urlformat", "urlformat = %q is not valid. Write a URL that begins with http:// or https://", urlFormat)
	}
	followRedirects, err := settings.boolean("follow_redirects")
	if err != nil {
		return curlRequestSettings{}, err
	}
	insecureSSL, err := settings.boolean("insecure_ssl")
	if err != nil {
		return curlRequestSettings{}, err
	}
	requestSettings := curlRequestSettings{
		urlFormat:       urlFormat,
		expectedText:    settings.text("expect", ""),
		followRedirects: followRedirects,
		insecureSSL:     insecureSSL,
		userAgent:       settings.text("agent", "deriba"),
	}
	return requestSettings, nil
}

// pageURL returns the URL to fetch. It contains the address of the gateway instead of GatewayHost, because
// Go's HTTP client cannot resolve this name.
func (settings curlRequestSettings) pageURL(host string, address net.IPAddr) string {
	if host == GatewayHost {
		return expandURLFormat(settings.urlFormat, address.String())
	}
	return expandURLFormat(settings.urlFormat, host)
}

// serverHostOf returns the name of the server in the URL. It can differ from the host of the target, because
// the setting urlformat can add a port or name another server. If the URL is invalid, the function returns
// host and the first check reports the error.
func serverHostOf(pageURL string, host string) string {
	parsedURL, err := url.Parse(pageURL)
	if err != nil || parsedURL.Hostname() == "" {
		return host
	}
	return parsedURL.Hostname()
}

// expandURLFormat replaces %host% in the URL format. It encloses IPv6 addresses in brackets and encodes the %
// of a zone as %25, for example "[fe80::1%25en0]". Hosts written as "host:port" are used unchanged.
func expandURLFormat(format string, host string) string {
	hostInURL := host
	addressText, zone, hasZone := strings.Cut(host, "%")
	address := net.ParseIP(addressText)
	isIPv6Address := address != nil && address.To4() == nil
	if isIPv6Address && hasZone {
		hostInURL = "[" + addressText + "%25" + zone + "]"
	} else if isIPv6Address {
		hostInURL = "[" + host + "]"
	}
	return strings.ReplaceAll(format, "%host%", hostInURL)
}

// timeWebPage calls fetchURL and also returns the address of the server to which the client connected. If the
// client followed redirects, this is the last server. The address is empty if the client did not connect.
func timeWebPage(ctx context.Context, network *networkFacts, pageURL string, settings curlRequestSettings) (time.Duration, string, error) {
	var serverAddress atomic.Value
	trace := &httptrace.ClientTrace{
		GotConn: func(connection httptrace.GotConnInfo) {
			address, _, err := net.SplitHostPort(connection.Conn.RemoteAddr().String())
			if err == nil {
				serverAddress.Store(address)
			}
		},
	}
	roundTripTime, err := fetchURL(httptrace.WithClientTrace(ctx, trace), network, pageURL, settings)
	address, _ := serverAddress.Load().(string)
	return roundTripTime, address, err
}

// fetchURL measures the time from the start of the name lookup until the whole body has been read. The time
// includes the name lookup, so fetchURL does not use the address that the sampling has already looked up.
//
// The time must not include the DNS query that discovers the NAT64 prefix of the network. Therefore, fetchURL
// translates an IPv4 address once before it starts timing. The network keeps the prefix, or the error, for
// the connection that follows.
func fetchURL(ctx context.Context, network *networkFacts, pageURL string, settings curlRequestSettings) (time.Duration, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return 0, hideSecrets(err)
	}
	literalAddress, err := netip.ParseAddr(request.URL.Hostname())
	if err == nil && literalAddress.Is4() {
		_, _, _ = network.translate(ctx, literalAddress, 0)
	}
	request.Header.Set("User-Agent", settings.userAgent)
	client := newCurlClient(settings, network)
	// The transport can continue to connect after the request has ended, to have a connection for a later
	// request. Without this call, a server that accepts connections but never responds would leave one open
	// connection per ping.
	defer client.CloseIdleConnections()
	startedAt := time.Now()
	response, err := client.Do(request)
	if err != nil {
		return 0, hideSecrets(err)
	}
	shownURL := withoutSecrets(pageURL)
	containsExpectedText, err := readBodyAndFind(response.Body, []byte(settings.expectedText))
	_ = response.Body.Close()
	elapsed := time.Since(startedAt)
	if err != nil {
		return 0, fmt.Errorf("cannot load the whole page %s: %w", shownURL, err)
	}
	if response.StatusCode >= http.StatusInternalServerError {
		return 0, &wrongAnswerError{message: fmt.Sprintf("the server responded with the HTTP status %d to the request for %s", response.StatusCode, shownURL)}
	}
	if !containsExpectedText {
		return 0, &wrongAnswerError{message: fmt.Sprintf("the page %s (HTTP status %d) does not contain the text %q",
			shownURL, response.StatusCode, settings.expectedText)}
	}
	return elapsed, nil
}

// withoutSecrets removes the user information, the query and the fragment from a URL. These parts can contain
// a password or a token, and the ping log stores the messages. The function does not parse the URL, because
// values of the setting urlformat contain %host% and are not valid URLs.
func withoutSecrets(pageURL string) string {
	secretStart := strings.IndexAny(pageURL, "?#")
	if secretStart >= 0 {
		pageURL = pageURL[:secretStart]
	}
	scheme, rest, hasScheme := strings.Cut(pageURL, "://")
	if !hasScheme {
		return pageURL
	}
	server, path, hasPath := strings.Cut(rest, "/")
	server = server[strings.LastIndex(server, "@")+1:]
	if hasPath {
		path = "/" + path
	}
	return scheme + "://" + server + path
}

// hideSecrets applies withoutSecrets to the URL in an error of the package net/http.
func hideSecrets(err error) error {
	var urlError *url.Error
	if errors.As(err, &urlError) {
		urlError.URL = withoutSecrets(urlError.URL)
	}
	return err
}

// readBodyAndFind reads the whole body in pieces and returns true if it contains text. The last len(text)-1
// bytes of each piece are searched together with the next piece, because text can span two pieces.
func readBodyAndFind(body io.Reader, text []byte) (bool, error) {
	found := len(text) == 0
	buffer := make([]byte, len(text)+bodyBufferBytes)
	carried := 0
	for {
		readBytes, err := body.Read(buffer[carried:])
		if readBytes > 0 {
			window := buffer[:carried+readBytes]
			if !found && bytes.Contains(window, text) {
				found = true
			}
			carried = min(len(window), max(len(text)-1, 0))
			copy(buffer, window[len(window)-carried:])
		}
		if errors.Is(err, io.EOF) {
			return found, nil
		}
		if err != nil {
			return found, err
		}
	}
}

// newCurlClient returns an HTTP client that opens a new connection for each ping, as curl does. It never uses
// a proxy, because the probe measures the path to the target.
func newCurlClient(settings curlRequestSettings, network *networkFacts) *http.Client {
	client := &http.Client{
		Transport: &http.Transport{
			Proxy:             nil,
			DisableKeepAlives: true,
			DialContext:       dialThroughNAT64(network),
			TLSClientConfig:   &tls.Config{InsecureSkipVerify: settings.insecureSSL},
		},
	}
	if !settings.followRedirects {
		client.CheckRedirect = useLastResponse
	}
	return client
}

// dialThroughNAT64 returns a dial function that connects to the NAT64 translation of an IPv4 address when the
// network requires one (see networkFacts.translate). It does not change host names and other addresses. The
// URL keeps the IPv4 address, so TLS checks the certificate against that address.
func dialThroughNAT64(network *networkFacts) func(ctx context.Context, networkName string, address string) (net.Conn, error) {
	var dialer net.Dialer
	return func(ctx context.Context, networkName string, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return dialer.DialContext(ctx, networkName, address)
		}
		literalAddress, err := netip.ParseAddr(host)
		if err != nil || !literalAddress.Is4() {
			return dialer.DialContext(ctx, networkName, address)
		}
		translated, isTranslated, err := network.translate(ctx, literalAddress, 0)
		if err != nil {
			return nil, untranslatableAddressError(host, err)
		}
		if !isTranslated {
			return dialer.DialContext(ctx, networkName, address)
		}
		return dialer.DialContext(ctx, networkName, net.JoinHostPort(translated.String(), port))
	}
}

// useLastResponse is a CheckRedirect function. The client returns the redirect as the response instead of
// following it.
func useLastResponse(_ *http.Request, _ []*http.Request) error {
	return http.ErrUseLastResponse
}
