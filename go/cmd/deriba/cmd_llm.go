package main

// `deriba llm` connects Claude or ChatGPT with the API key of the user.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"deriba/internal/assistant"
	"deriba/internal/company"
)

const llmUsage = `usage: deriba llm [status] [--json]
       deriba llm connect
       deriba llm disconnect
       deriba llm limit DOLLARS

Connect Claude or ChatGPT with your own API key to ask questions in your own
words and to receive explanations of problems. Anthropic charges about 4 cents
for an answer from Claude, and OpenAI charges about 2 cents for an answer from
ChatGPT. Subscriptions to Claude or ChatGPT do not include API keys, which you
create separately at these addresses.
  Claude   https://platform.claude.com/settings/keys
  ChatGPT  https://platform.openai.com/settings/organization/api-keys

` + "`deriba llm connect`" + ` reads the key from the terminal or from the standard input,
recognizes whether it belongs to Claude or ChatGPT, and stores it in a file that
only you can read. The new key replaces the previous one. Deriba sends keys for
Claude only to Anthropic, and keys for ChatGPT only to OpenAI.

For an answer, Claude or ChatGPT receives your question, the previous question
with its answer if they are less than 10 minutes old, the state of the
connection, the latest problems and repairs, and your rules for repairs. Claude
and ChatGPT can also request the measurements of up to 24 hours and let Deriba
check whether this computer can reach a website. Deriba replaces IP addresses
and the names of your computer, VPNs, proxies and servers with placeholders such
as [VPN 1], but not the names of your targets, such as Internet.Cloudflare.

If Deriba detects a problem that it cannot repair, it asks for an explanation
automatically, at most once a day for the same problem. After an answer that is
not usable, Deriba repeats the question an hour later.

When the costs of a month reach your limit, Deriba does not send any more
questions until the next month. The limit is $5 unless you change it with
` + "`deriba llm limit`" + `.

If your company provides an API key, Deriba sends your questions through the
server of the company first. Deriba uses your own key only if it does not
receive a usable answer from this server.

options:
  --json  print the status as JSON`

func llmSubcommands() []command {
	return []command{
		{name: "status", usage: llmUsage, run: runLLMStatus},
		{name: "connect", usage: llmUsage, run: runLLMConnect},
		{name: "disconnect", usage: llmUsage, run: runLLMDisconnect},
		{name: "limit", usage: llmUsage, run: runLLMLimit},
	}
}

func runLLM(invocation *invocation, arguments []string) int {
	if len(arguments) == 0 || strings.HasPrefix(arguments[0], "-") {
		return runLLMStatus(invocation, arguments)
	}
	return runSubcommand(invocation, "llm", llmUsage, llmSubcommands(), arguments)
}

type llmDocument struct {
	// Model is the name of the connected model. It is empty if the user has not connected a service.
	Model               string  `json:"model"`
	MonthlyLimitDollars float64 `json:"monthly_limit_dollars"`
	// Service is empty if Model is empty.
	Service assistant.Service `json:"service"`
	// CompanyService belongs to the API key of the company. Deriba asks it first. It is empty if the computer is
	// not connected to a company, or if the company does not have a key.
	CompanyService assistant.Service `json:"company_service"`
	SpentDollars   float64           `json:"spent_dollars"`
}

func runLLMStatus(invocation *invocation, arguments []string) int {
	flagSet := newFlagSet("llm status")
	outputJSON := flagSet.Bool("json", false, "")
	problem := parseFlagsWithoutArguments(flagSet, arguments)
	if problem != nil {
		return printUsageProblem(invocation, llmUsage, problem)
	}
	settings, err := assistant.ReadSettings(llmSettingsPath(invocation))
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	spent, err := llmLedger(invocation, settings).Dollars(time.Now())
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	document := llmDocument{MonthlyLimitDollars: settings.MonthlyLimitDollars, SpentDollars: spent}
	service := assistant.ServiceOf(settings.Key())
	if service != "" {
		document.Service, document.Model = service, service.Model()
	}
	state := company.ReadState(companyStatePath(invocation))
	document.CompanyService = assistant.Service(state.Service)
	if *outputJSON {
		return printJSON(invocation, document)
	}
	if document.CompanyService != "" {
		fmt.Fprintf(invocation.stdout, "Deriba first sends your questions to %s through the server of %s.\n", document.CompanyService.Name(), state.Company)
	} else if document.Model == "" {
		fmt.Fprintln(invocation.stdout, "Neither Claude nor ChatGPT is connected. If you want to ask questions in your own words, connect one of them with `deriba llm connect`.")
	}
	if document.Model == "" {
		return exitSuccess
	}
	fmt.Fprintf(invocation.stdout, "%s is connected with your own API key (model %s). This month, the answers have cost about $%.2f of your limit of $%.2f.\n",
		service.Name(), document.Model, spent, settings.MonthlyLimitDollars)
	return exitSuccess
}

// checkKey returns an error if the service rejects the key. Tests replace this function.
var checkKey = func(ctx context.Context, key string) error {
	return assistant.New(key, assistant.Ledger{}).Check(ctx)
}

const timeoutOfKeyCheck = 20 * time.Second

func runLLMConnect(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("llm connect"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, llmUsage, problem)
	}
	path := llmSettingsPath(invocation)
	settings, err := assistant.ReadSettings(path)
	if err != nil && !errors.Is(err, assistant.ErrSettings) {
		return printFailure(invocation, "%v", err)
	}
	key, err := readKey(invocation)
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	ctx, stop := context.WithTimeout(context.Background(), timeoutOfKeyCheck)
	defer stop()
	name := assistant.ServiceOf(key).Name()
	err = checkKey(ctx, key)
	if err != nil {
		return printFailure(invocation, "Deriba could not connect %s: %v", name, err)
	}
	settings.SetKey(key)
	err = settings.Write(path)
	if err != nil {
		return printFailure(invocation, "Deriba could not store the API key: %v", err)
	}
	fmt.Fprintf(invocation.stdout, "%s is connected. %s\nYou can now ask questions, for example with `deriba ask \"Why was the connection slow today?\"`.\n",
		name, sentenceOfLimit(settings.MonthlyLimitDollars))
	return exitSuccess
}

// argumentOrInput returns the argument, or one line of input if the argument is "-". Other users of the computer
// can see the arguments of a process, but not its input.
func argumentOrInput(invocation *invocation, argument string) (string, error) {
	if argument != "-" {
		return argument, nil
	}
	line, err := bufio.NewReader(invocation.stdin).ReadString('\n')
	line = strings.TrimSpace(line)
	if line == "" || err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("the command did not receive any text through the standard input")
	}
	return line, nil
}

// readKey reads the key from one line of input. A terminal does not display the key.
func readKey(invocation *invocation) (string, error) {
	if isInteractive(invocation) {
		printWrapped(invocation, "Deriba sends your questions, the state of your connection and the latest problems and repairs to the company that issued your API key, "+
			"which is Anthropic for Claude and OpenAI for ChatGPT. Before the transmission, Deriba replaces IP addresses and the names of your computer, VPNs, proxies and servers with placeholders. "+
			"If Deriba detects a problem that it cannot repair, it asks for an explanation automatically, at most once a day for the same problem.")
		fmt.Fprintln(invocation.stdout, "\nCreate the API key for Claude at https://platform.claude.com/settings/keys\nor for ChatGPT at https://platform.openai.com/settings/organization/api-keys.")
		fmt.Fprint(invocation.stdout, "\nPaste the API key, which remains invisible, and press Enter: ")
		restore := hideInput(invocation.stdin)
		defer func() {
			restore()
			fmt.Fprintln(invocation.stdout)
		}()
	}
	line, err := bufio.NewReader(invocation.stdin).ReadString('\n')
	key := strings.TrimSpace(line)
	if key == "" || err != nil && !errors.Is(err, io.EOF) {
		return "", errors.New("the input does not contain an API key")
	}
	if strings.ContainsAny(key, " \t") {
		return "", errors.New("the input is not an API key, because it contains a space")
	}
	if assistant.ServiceOf(key) == "" {
		return "", errors.New("the input is not an API key of Anthropic or OpenAI, because it does not begin with sk-")
	}
	return key, nil
}

// hideInput turns off the echo of the terminal and returns a function that restores it.
func hideInput(stdin io.Reader) func() {
	file, isFile := stdin.(*os.File)
	if !isFile {
		return func() {}
	}
	descriptor := int(file.Fd())
	old, err := unix.IoctlGetTermios(descriptor, readTermios)
	if err != nil {
		return func() {}
	}
	hidden := *old
	hidden.Lflag &^= unix.ECHO
	_ = unix.IoctlSetTermios(descriptor, writeTermios, &hidden)
	restore := func() { _ = unix.IoctlSetTermios(descriptor, writeTermios, old) }
	// After Control-C, the terminal must display input again.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-interrupts
		restore()
		os.Exit(exitFailure)
	}()
	return func() {
		signal.Stop(interrupts)
		restore()
	}
}

func runLLMDisconnect(invocation *invocation, arguments []string) int {
	problem := parseFlagsWithoutArguments(newFlagSet("llm disconnect"), arguments)
	if problem != nil {
		return printUsageProblem(invocation, llmUsage, problem)
	}
	path := llmSettingsPath(invocation)
	settings, err := assistant.ReadSettings(path)
	service := assistant.ServiceOf(settings.Key())
	if err == nil || errors.Is(err, assistant.ErrSettings) {
		settings.SetKey("")
		err = settings.Write(path)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	if service == "" {
		// The file was damaged or did not contain a key.
		fmt.Fprintln(invocation.stdout, "Deriba has not stored an API key for Claude or ChatGPT on this computer.")
		return exitSuccess
	}
	fmt.Fprintf(invocation.stdout, "Deriba deleted your API key for %s from this computer. If other programs do not use the key, delete it in your account at %s as well.\n",
		service.Name(), service.Operator())
	return exitSuccess
}

// highestLimitDollars prevents typing errors that would result in an extremely high limit.
const highestLimitDollars = 1000

func runLLMLimit(invocation *invocation, arguments []string) int {
	words, problem := parseFlags(newFlagSet("llm limit"), arguments)
	var dollars float64
	if problem == nil && len(words) == 1 {
		var err error
		dollars, err = strconv.ParseFloat(strings.TrimPrefix(words[0], "$"), 64)
		if err != nil || !(dollars >= 0 && dollars <= highestLimitDollars) {
			problem = newUsageProblem("DOLLARS must be a number from 0 to %d", highestLimitDollars)
		}
	} else if problem == nil {
		problem = newUsageProblem("llm limit requires the highest costs per month in DOLLARS")
	}
	if problem != nil {
		return printUsageProblem(invocation, llmUsage, problem)
	}
	path := llmSettingsPath(invocation)
	settings, err := assistant.ReadSettings(path)
	if err == nil {
		settings.MonthlyLimitDollars = dollars
		err = settings.Write(path)
	}
	if err != nil {
		return printFailure(invocation, "%v", err)
	}
	fmt.Fprintln(invocation.stdout, sentenceOfLimit(dollars))
	return exitSuccess
}

func sentenceOfLimit(dollars float64) string {
	return fmt.Sprintf("When the costs of a month reach $%.2f, Deriba does not send any more questions until the next month.", dollars)
}
