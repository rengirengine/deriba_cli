package main

// This file contains the tools with which an LLM can request measurements. The tools do not change anything.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"syscall"
	"time"

	"deriba/internal/analysis"
	"deriba/internal/assistant"
	"deriba/internal/config"
	"deriba/internal/pinglog"
)

const (
	// longestLook is the longest time window that look_at_time accepts.
	longestLook      = 24 * time.Hour
	timeoutOfWebsite = 10 * time.Second
	// longestNameOfWebsite exceeds the length of normal host names. Without a limit, an LLM could transmit data
	// of the user in a long host name.
	longestNameOfWebsite = 50
	timeOfTools          = "2006-01-02T15:04"
)

var errNotMeasured = errors.New("Deriba does not have measurements of this time")

// These descriptions tell an LLM when to use a tool and what it returns. Both `deriba ask` and `deriba mcp`
// use them.
const (
	descriptionOfLook = "Returns the measurements of a past time window: the location and the cause of a problem, the Wi-Fi signal, the traffic and the outages. " +
		"Use it if the person mentions a time or if the problem is over. " +
		"For a time such as 3 pm, begin about 15 minutes earlier and end about 30 minutes later. " +
		"The window can have up to 24 hours. The tool returns an error if Deriba does not have measurements of this time."
	descriptionOfWebsite = "Opens the home page of a website from this Mac. Returns the status and the duration, or the reason why the website did not open. " +
		"A status from 300 to 399 leads to another address and means that the website works. " +
		"Use it if the person asks about a website or a service, or if the card mentions one. " +
		"Select the usual host of a service, such as teams.microsoft.com for Teams. The result describes only the current moment."
)

func (desk *repairDesk) toolsFor(now time.Time) []assistant.Tool {
	return []assistant.Tool{
		{
			Name:        "look_at_time",
			Description: descriptionOfLook,
			Fields: []assistant.Field{
				{Name: "from", Description: "Local time, such as 2026-12-27T14:45"},
				{Name: "to", Description: "Local time, such as 2026-12-27T15:30"},
			},
			Run: func(_ context.Context, fields map[string]string) (string, error) {
				return desk.lookAtTime(fields["from"], fields["to"], now)
			},
		},
		{
			Name:        "check_website",
			Description: descriptionOfWebsite,
			Fields:      []assistant.Field{{Name: "host", Description: "The host, such as github.com, or a placeholder such as [server 1]"}},
			Run: func(ctx context.Context, fields map[string]string) (string, error) {
				return openWebsite(ctx, fields["host"])
			},
		},
	}
}

// windowOfTool parses the time window that an LLM has chosen. An end in the future is replaced by the current
// time.
func windowOfTool(from string, to string, now time.Time) (timeWindow, error) {
	start, startErr := time.ParseInLocation(timeOfTools, from, time.Local)
	end, endErr := time.ParseInLocation(timeOfTools, to, time.Local)
	if startErr != nil || endErr != nil || !end.After(start) || start.After(now) {
		return timeWindow{}, errors.New("the window is not valid. It must be in the past, such as from 2026-12-27T14:45 to 2026-12-27T15:30")
	}
	if end.Sub(start) > longestLook {
		return timeWindow{}, errors.New("the window has more than 24 hours")
	}
	if end.After(now) {
		end = now
	}
	return timeWindow{start: start, end: end}, nil
}

func (desk *repairDesk) lookAtTime(from string, to string, now time.Time) (string, error) {
	window, err := windowOfTool(from, to, now)
	if err != nil {
		return "", err
	}
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return "", errNotMeasured
	}
	document, err := diagnose(desk.invocation, configuration, window)
	if err != nil {
		return "", errNotMeasured
	}
	problems, err := desk.problemsSince(window.start, window.end)
	if err != nil {
		return "", errNotMeasured
	}
	content, err := json.Marshal(struct {
		Severity     string                `json:"severity"`
		Summary      string                `json:"summary"`
		Explanation  []string              `json:"explanation"`
		Observations []string              `json:"observations"`
		Link         analysis.LinkDocument `json:"link"`
		Problems     []assistant.Problem   `json:"problems"`
	}{
		string(document.Severity), document.Summary, document.Explanation, document.Observations, document.Link, problems,
	})
	return string(content), err
}

// listHops returns the document of `deriba hops` for the first target with a known route. It omits the
// domains and hides the names of the routers, because they often contain a city.
func (desk *repairDesk) listHops(names *assistant.Names, from string, to string, now time.Time) (string, error) {
	window, err := windowOfTool(from, to, now)
	if err != nil {
		return "", err
	}
	configuration, err := loadConfiguration(desk.invocation, desk.invocation.paths.ConfigurationFile.Path)
	if err != nil {
		return "", errNotMeasured
	}
	targets := configuration.MeasuredTargets()
	index := slices.IndexFunc(targets, func(target *config.TargetSection) bool {
		routes, err := pinglog.ReadRoutes(configuration.General.DataDirectory, target.Identifier, window.start)
		_, isKnown := routeAt(routes, window.end)
		return err == nil && isKnown
	})
	if index < 0 {
		return "", errors.New("Deriba does not have measurements of the route at this time. " +
			"The user can add the line \"probe = Traceroute\" to a target of the configuration")
	}
	var text bytes.Buffer
	printer := *desk.invocation
	printer.stdout, printer.stderr = &text, io.Discard
	exitCode := runHops(&printer, []string{
		"--json", "--since", window.start.Format(time.RFC3339), "--until", window.end.Format(time.RFC3339), targets[index].Identifier,
	})
	var document hopsDocument
	if exitCode != exitSuccess || json.Unmarshal(text.Bytes(), &document) != nil {
		return "", errNotMeasured
	}
	// The paths of these files contain the user name.
	document.Target.DataFilePath = ""
	for index := range document.Hops {
		hop := &document.Hops[index]
		hop.DataFilePath, hop.Domain = "", nil
		for _, name := range hop.Names {
			names.Hide("router", name)
		}
	}
	content, err := json.Marshal(document)
	return names.Cover(string(content)), err
}

// clientOfWebsites does not follow redirects. Otherwise, a website could make this computer send requests to
// programs in the local network, and an error could belong to another host than the one in the answer.
var clientOfWebsites = &http.Client{
	Timeout:       timeoutOfWebsite,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// hostOfWebsite validates the host name that an LLM has chosen.
func hostOfWebsite(text string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(text))
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") || strings.ContainsAny(host, "/:@?# ") || len(host) > longestNameOfWebsite {
		return "", fmt.Errorf("the host is not valid. Use a name such as github.com with at most %d characters, without https:// and without a path", longestNameOfWebsite)
	}
	return host, nil
}

func openWebsite(ctx context.Context, text string) (string, error) {
	host, err := hostOfWebsite(text)
	if err != nil {
		return "", err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+"/", http.NoBody)
	if err != nil {
		return "", err
	}
	start := time.Now()
	response, err := clientOfWebsites.Do(request)
	took := time.Since(start).Seconds()
	if err != nil {
		return describeFailureOfWebsite(host, took, err), nil
	}
	_ = response.Body.Close()
	return fmt.Sprintf("%s responded with status %d after %.1f seconds.", host, response.StatusCode, took), nil
}

// describeFailureOfWebsite explains why this Mac could not reach a website. An LLM receives only these sentences, because
// the error can contain the address of the DNS server and texts that the website chose.
func describeFailureOfWebsite(host string, seconds float64, err error) string {
	var networkErr net.Error
	var nameErr *net.DNSError
	var certificateErr *tls.CertificateVerificationError
	switch {
	case errors.As(err, &networkErr) && networkErr.Timeout():
		return fmt.Sprintf("%s did not respond within %.1f seconds.", host, seconds)
	case errors.As(err, &nameErr) && nameErr.IsNotFound:
		// macOS returns the same error if the name does not exist and if this Mac cannot reach a DNS server.
		return "This Mac did not find an IP address for the name " + host + "."
	case errors.As(err, &certificateErr):
		return "The certificate of " + host + " is not valid."
	case errors.Is(err, syscall.ECONNREFUSED):
		return host + " refused the connection."
	}
	return "This Mac could not reach " + host + "."
}
