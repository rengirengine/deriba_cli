package company

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"deriba/internal/textfmt"
)

const (
	timeoutOfContact = 20 * time.Second
	timeoutOfDial    = 5 * time.Second
	// mostAddresses is the number of server addresses that the client stores.
	mostAddresses = 4
	// longestReply is the size limit in bytes for a response of the server.
	longestReply = 1 << 20
)

// ErrRemoved is returned after the company removed this computer.
var ErrRemoved = errors.New("your company has removed this computer")

// Client sends requests to the server of a company.
type Client struct {
	Server string
	Token  string
	HTTP   *http.Client

	mutex     sync.Mutex
	addresses []string
}

// NewClient returns a client that can also use earlier addresses of the server.
func NewClient(server string, token string, addresses []string) *Client {
	client := &Client{Server: server, Token: token, addresses: slices.Clone(addresses)}
	client.HTTP = &http.Client{
		// http.Client.Timeout is not set, because questions to Claude and ChatGPT also use this client and their
		// responses take longer. Each request has its own timeout.
		Transport: &http.Transport{
			DialContext: client.dial, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12},
			ForceAttemptHTTP2: true, IdleConnTimeout: time.Minute, TLSHandshakeTimeout: timeoutOfDial,
			// The client bypasses the proxy, because the company must be able to repair a broken proxy.
			Proxy: nil,
		},
		// Do not follow redirects, because the token could then be sent to another server.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return client
}

// Addresses returns the latest addresses to which the client connected.
func (client *Client) Addresses() []string {
	client.mutex.Lock()
	defer client.mutex.Unlock()
	return slices.Clone(client.addresses)
}

// dial uses the stored addresses if the connection by name fails, for example because the DNS server is not
// responding. TLS still verifies the certificate against the host name.
func (client *Client) dial(ctx context.Context, network string, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	dialer := &net.Dialer{Timeout: timeoutOfDial}
	connection, err := dialer.DialContext(ctx, network, address)
	if err == nil {
		client.remember(connection.RemoteAddr())
		return connection, nil
	}
	if net.ParseIP(host) != nil {
		return nil, err
	}
	for _, known := range client.Addresses() {
		connection, knownErr := dialer.DialContext(ctx, network, net.JoinHostPort(known, port))
		if knownErr == nil {
			return connection, nil
		}
	}
	return nil, err
}

func (client *Client) remember(address net.Addr) {
	host, _, err := net.SplitHostPort(address.String())
	if err != nil {
		return
	}
	client.mutex.Lock()
	defer client.mutex.Unlock()
	client.addresses = slices.DeleteFunc(client.addresses, func(known string) bool { return known == host })
	client.addresses = slices.Insert(client.addresses, 0, host)
	client.addresses = client.addresses[:min(len(client.addresses), mostAddresses)]
}

// Join connects this computer to the company of the code. earlierToken proves the identity of a computer that
// was already connected. It is empty for a new computer.
func Join(ctx context.Context, server string, code string, earlierToken string, machine string, computer Computer) (Membership, []string, error) {
	client := NewClient(server, "", nil)
	request := struct {
		Code     string   `json:"code"`
		Token    string   `json:"token"`
		Machine  string   `json:"machine"`
		Computer Computer `json:"computer"`
	}{code, earlierToken, machine, computer}
	var reply struct {
		Token   string `json:"token"`
		Company string `json:"company"`
	}
	err := client.post(ctx, "/mac/join", request, &reply)
	if err == nil && reply.Token == "" {
		err = errors.New("the server of your company did not send an access token for this computer")
	}
	return Membership{Server: server, Token: reply.Token, Company: plainText(reply.Company), Salt: rand.Text()}, client.Addresses(), err
}

func (client *Client) Contact(ctx context.Context, report Report) (Reply, error) {
	// A missing or unknown repair level in the reply allows only advice (see repair.CompanyRules.With).
	var reply Reply
	err := client.post(ctx, "/mac/contact", report, &reply)
	reply.Company = plainText(reply.Company)
	return reply, err
}

// longestText is the maximum number of characters in a name or a message from the server.
const longestText = 200

// plainText removes control characters from a text of the server, so that it cannot control the terminal.
func plainText(text string) string {
	return textfmt.Shorten(strings.TrimSpace(textfmt.Printable(text)), longestText)
}

func (client *Client) post(ctx context.Context, path string, content any, reply any) error {
	ctx, stop := context.WithTimeout(ctx, timeoutOfContact)
	defer stop()
	body, err := json.Marshal(content)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, client.Server+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	if client.Token != "" {
		request.Header.Set("Authorization", "Bearer "+client.Token)
	}
	response, err := client.HTTP.Do(request)
	if err != nil {
		return fmt.Errorf("Deriba cannot reach the server of your company: %w", err)
	}
	defer response.Body.Close()
	answer, err := io.ReadAll(io.LimitReader(response.Body, longestReply))
	if err != nil {
		return fmt.Errorf("Deriba did not receive the complete response of the server of your company: %w", err)
	}
	switch response.StatusCode {
	case http.StatusOK:
		err = json.Unmarshal(answer, reply)
		if err != nil {
			return fmt.Errorf("Deriba cannot read the response of the server of your company: %w", err)
		}
		return nil
	case http.StatusUnauthorized:
		return ErrRemoved
	}
	var problem struct {
		Detail any `json:"detail"`
	}
	_ = json.Unmarshal(answer, &problem)
	if text, isText := problem.Detail.(string); isText {
		return errors.New(plainText(text))
	}
	return fmt.Errorf("the server of your company responded with the HTTP status %d", response.StatusCode)
}
