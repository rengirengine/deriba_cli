package main

// `deriba mcp` provides the functions of Deriba to the Claude app, the ChatGPT app and other clients of the
// Model Context Protocol. The tools cannot change settings. To make a repair, the user must give permission in
// the app or in the terminal.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"deriba/internal/assistant"
	"deriba/internal/card"
	"deriba/internal/system"
)

const mcpUsage = `usage: deriba mcp

Add Deriba to the settings of the Claude app, the ChatGPT app, Claude Code or
Codex if you want to ask them questions such as "Why was my connection
interrupted at 3?". These programs then start deriba mcp themselves and read
your measurements over the Model Context Protocol, which does not require an API
key.

Claude Code:
  claude mcp add deriba -- deriba mcp

Claude app, in the file claude_desktop_config.json:
  {"mcpServers": {"deriba": {"command": "/path/to/deriba", "args": ["mcp"]}}}

ChatGPT app for Mac and Codex, which share the file ~/.codex/config.toml:
  [mcp_servers.deriba]
  command = "/path/to/deriba"
  args = ["mcp"]

Claude and ChatGPT can read the state of the connection, the measurements, the
latest problems and the route to the internet, or let Deriba check whether this
computer can reach a website. They can recommend a repair, but Deriba makes it
only after you have given your permission in the Deriba app or in a terminal.
Deriba replaces IP addresses and names with placeholders, as described in
` + "`deriba help llm`" + `.`

func runMCP(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("mcp"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, mcpUsage, problem)
	}
	ctx, stop := repairContext()
	defer stop()
	transport := &mcp.IOTransport{Reader: io.NopCloser(invocation.stdin), Writer: writeCloser{invocation.stdout}}
	err := newMCPServer(invocation).Run(ctx, transport)
	if err != nil && ctx.Err() == nil && !errors.Is(err, io.EOF) {
		return printFailure(invocation, "the connection to the program that started `deriba mcp` failed: %v", err)
	}
	return exitSuccess
}

// writeCloser prevents the transport from closing the standard output.
type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }

type noInput struct{}

type timeInput struct {
	From string `json:"from" jsonschema:"local time, such as 2026-12-27T14:45"`
	To   string `json:"to" jsonschema:"local time, such as 2026-12-27T15:30"`
}

type daysInput struct {
	Days int `json:"days" jsonschema:"the number of days until now, from 1 to 30"`
}

type websiteInput struct {
	Host string `json:"host" jsonschema:"the host, such as github.com"`
}

// mostDaysOfMCP limits the length of the list of problems.
const mostDaysOfMCP = 30

func newMCPServer(invocation *invocation) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{Name: "deriba", Title: "Deriba", Version: version}, nil)
	// All tools share the placeholders, so that [address 1] is the same device in all responses.
	names := &assistant.Names{}
	add := func(name string, title string, description string) *mcp.Tool {
		isOpen := false
		return &mcp.Tool{Name: name, Description: description, Annotations: &mcp.ToolAnnotations{
			Title: title, ReadOnlyHint: true, IdempotentHint: true, OpenWorldHint: &isOpen,
		}}
	}
	mcp.AddTool(server, add("get_card", "Check the internet connection",
		"Returns the current state of the internet connection, the cause of a problem, the repair that Deriba offers, the latest repairs and the rules of the user. Call this tool first."),
		answerOfTool(invocation, names, func(ctx context.Context, desk *repairDesk, _ noInput) (string, error) {
			input, err := desk.look(ctx)
			if err != nil {
				return "", err
			}
			request := desk.requestOf(input, desk.newCard(input), "")
			content, err := json.Marshal(request.Case)
			return string(content), err
		}))
	mcp.AddTool(server, add("look_at_time", "Read the measurements of a past time", descriptionOfLook),
		answerOfTool(invocation, names, func(_ context.Context, desk *repairDesk, window timeInput) (string, error) {
			return desk.lookAtTime(window.From, window.To, time.Now())
		}))
	mcp.AddTool(server, add("list_problems", "List the latest problems",
		"Returns up to ten periods of outages or packet loss with their locations, starting with the latest one. Periods of less than 5 seconds are not included."),
		answerOfTool(invocation, names, func(_ context.Context, desk *repairDesk, window daysInput) (string, error) {
			if window.Days < 1 || window.Days > mostDaysOfMCP {
				return "", fmt.Errorf("days must be from 1 to %d", mostDaysOfMCP)
			}
			now := time.Now()
			problems, err := desk.problemsSince(now.AddDate(0, 0, -window.Days), now)
			if err != nil {
				return "", errNotMeasured
			}
			content, err := json.Marshal(problems)
			return string(content), err
		}))
	mcp.AddTool(server, add("list_hops", "List the routers on the route to the internet",
		"Returns the packet loss and the round-trip times of each router between this computer and a server on the internet, and the hop at which the packet loss begins. "+
			"Hop 1 is usually the router of the user, and most of the following routers belong to the internet provider. Use this tool to identify a router that is slow or loses packets. The window can have up to 24 hours."),
		answerOfTool(invocation, names, func(_ context.Context, desk *repairDesk, window timeInput) (string, error) {
			return desk.listHops(names, window.From, window.To, time.Now())
		}))
	website := add("check_website", "Check a website", descriptionOfWebsite)
	*website.Annotations.OpenWorldHint = true
	mcp.AddTool(server, website,
		answerOfTool(invocation, names, func(ctx context.Context, _ *repairDesk, website websiteInput) (string, error) {
			return openWebsite(ctx, website.Host)
		}))
	mcp.AddTool(server, add("write_report", "Write a report for the internet provider",
		"Returns a report about the problems of the internet provider in the last 7 days. Give it to the user without changes."),
		answerOfTool(invocation, names, func(_ context.Context, desk *repairDesk, _ noInput) (string, error) {
			answer := desk.reportFromBox(card.Card{})
			if answer.Copy == nil {
				return strings.Join(slices.DeleteFunc([]string{answer.Headline, answer.Result, answer.Tip}, func(text string) bool { return text == "" }), " "), nil
			}
			return answer.Copy.Text, nil
		}))
	mcp.AddTool(server, add("show_repair", "Show the repair to the user",
		"Opens Deriba with the repair that it offers. The user must give permission there. You cannot make a repair yourself, so never claim that you did."),
		answerOfTool(invocation, names, showRepair))
	return server
}

// answerOfTool returns a handler that replaces names and addresses in the result with placeholders.
func answerOfTool[Input any](
	invocation *invocation, names *assistant.Names, answer func(ctx context.Context, desk *repairDesk, arguments Input) (string, error),
) mcp.ToolHandlerFor[Input, any] {
	return func(ctx context.Context, _ *mcp.CallToolRequest, arguments Input) (*mcp.CallToolResult, any, error) {
		desk, err := openDeskOfUser(ctx, invocation)
		if err != nil {
			return nil, nil, err
		}
		desk.hideNames(names, system.ReadSettings(ctx, desk.crew.Own.Runner))
		text, err := answer(ctx, desk, arguments)
		if err != nil {
			return nil, nil, err
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: names.Cover(text)}}}, nil, nil
	}
}

const identifierOfApp = "org.deriba.Deriba"

// openApp opens the Mac app. Tests replace it.
var openApp = func(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return errors.ErrUnsupported
	}
	return exec.CommandContext(ctx, "open", "-b", identifierOfApp).Run()
}

func showRepair(ctx context.Context, desk *repairDesk, _ noInput) (string, error) {
	input, err := desk.look(ctx)
	if err != nil {
		return "", err
	}
	present := desk.newCard(input)
	if present.Action == nil {
		return strings.TrimSpace("Deriba does not offer a repair at the moment. " + present.Headline + " " + present.Advice), nil
	}
	proposal := fmt.Sprintf("Deriba offers this repair: %s. Consequences: %s", present.Action.Label, present.Risk)
	err = openApp(ctx)
	if err != nil {
		return proposal + " The user must run `deriba` in a terminal and give permission there.", nil //nolint:nilerr // The command works without the app.
	}
	return proposal + " The Deriba app is open. The user must give permission there.", nil
}
