package main

// This file forwards the questions of all users of a Mac to the LLM of their company. Only the account of the
// recorder can read the token of the Mac. Therefore, the users send their questions to a socket of the
// recorder, which adds the token and returns the response. The users never receive the token. The tasks for
// Claude Code and Codex use the same socket (company_tasks.go).

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"time"

	"golang.org/x/net/netutil"

	"deriba/internal/assistant"
	"deriba/internal/company"
	"deriba/internal/repair"
)

const (
	// pathToClaude and pathToChatGPT are the paths of the only requests that the recorder forwards directly to
	// the server.
	pathToClaude  = "/mac/claude/v1/messages"
	pathToChatGPT = "/mac/chatgpt/v1/responses"
	// mostQuestionsPerHour limits the requests of all users together. One question requires up to five requests.
	// The server has an additional daily limit.
	mostQuestionsPerHour = 40
	// longestQuestionBytes is also the limit of the server.
	longestQuestionBytes = 200_000
	mostOpenQuestions    = 8
	// timeOfReading and timeOfQuestion are timeouts. They protect the recorder against clients that stop sending
	// or reading.
	timeOfReading  = 5 * time.Second
	timeOfQuestion = 2 * time.Minute
)

// worksForAllUsers returns true in the recorder that is installed for all users of a Mac and in the commands
// of these users.
func worksForAllUsers(invocation *invocation) bool {
	return invocation.paths.StateDirectory.Path == filepath.Join(systemPlaceOfMac().directory, "state", "deriba")
}

// companySocketPath is in a directory in which only the account of the recorder can create files, so other
// users cannot replace the socket.
func companySocketPath(invocation *invocation) string {
	return filepath.Join(invocation.paths.StateDirectory.Path, "company.sock")
}

// addressOfRecorder is the server address for a user who cannot read the token. Its host name is irrelevant,
// because clientOfRecorder always connects to the socket.
const addressOfRecorder = "http://recorder"

func clientOfRecorder(invocation *invocation) *http.Client {
	return &http.Client{Transport: &http.Transport{DialContext: func(ctx context.Context, _ string, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", companySocketPath(invocation))
	}}}
}

// throughRecorder returns the LLM of the company for a user who cannot read the token.
func throughRecorder(invocation *invocation, service assistant.Service) assistant.Assistant {
	return assistant.NewCompany(service, addressOfRecorder, "added-by-the-recorder", clientOfRecorder(invocation))
}

// companyQuestions forwards questions to the server of the company.
type companyQuestions struct {
	invocation *invocation
	// peerOf returns the ID of the user at the other end of a connection. mayAsk returns true if this user may
	// ask questions and receive tasks. Tests replace both functions.
	peerOf func(connection *net.UnixConn) (uint32, error)
	mayAsk func(userID uint32) bool
	tasks  *companyTasks

	questions hourlyLimit
}

type hourlyLimit struct {
	mutex sync.Mutex
	times []time.Time
}

// isNextAllowed returns false if the limit was reached in the last hour. Otherwise, it counts this call.
func (limit *hourlyLimit) isNextAllowed(now time.Time, most int) bool {
	limit.mutex.Lock()
	defer limit.mutex.Unlock()
	limit.times = slices.DeleteFunc(limit.times, func(earlier time.Time) bool { return now.Sub(earlier) > time.Hour })
	if len(limit.times) >= most {
		return false
	}
	limit.times = append(limit.times, now)
	return true
}

func newCompanyQuestions(invocation *invocation) *companyQuestions {
	return &companyQuestions{
		invocation: invocation, peerOf: repair.PeerOf,
		// The helper accepts requests from the same users.
		mayAsk: repair.MayAsk,
		tasks:  &companyTasks{connection: companyConnection{invocation: invocation}},
	}
}

// serve responds to requests until the context ends.
func (questions *companyQuestions) serve(ctx context.Context) error {
	listener, err := repair.ListenAsHelper(companySocketPath(questions.invocation))
	if err != nil {
		return err
	}
	routes := http.NewServeMux()
	routes.Handle("POST "+pathToClaude, questions)
	routes.Handle("POST "+pathToChatGPT, questions)
	questions.tasks.addTo(routes)
	server := &http.Server{Handler: routes, ReadHeaderTimeout: timeOfReading, IdleTimeout: timeOfReading, WriteTimeout: timeOfQuestion}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	err = server.Serve(netutil.LimitListener(listenerForUsers{listener, questions}, mostOpenQuestions))
	if ctx.Err() != nil && errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// listenerForUsers closes the connections of users without permission.
type listenerForUsers struct {
	*net.UnixListener
	questions *companyQuestions
}

// connectionOfUser passes the user ID to the request handlers as the remote address.
type connectionOfUser struct {
	*net.UnixConn
	userID uint32
}

func (connection connectionOfUser) RemoteAddr() net.Addr {
	return &net.UnixAddr{Net: "unix", Name: strconv.FormatUint(uint64(connection.userID), 10)}
}

// userOf returns the user ID from the remote address of a request (see connectionOfUser).
func userOf(request *http.Request) (uint32, error) {
	number, err := strconv.ParseUint(request.RemoteAddr, 10, 32)
	return uint32(number), err
}

func (listener listenerForUsers) Accept() (net.Conn, error) {
	for {
		connection, err := listener.AcceptUnix()
		if err != nil {
			return nil, err
		}
		userID, err := listener.questions.peerOf(connection)
		// A user who is no longer logged in at the screen must still learn that their current task was stopped.
		if err == nil && (listener.questions.mayAsk(userID) || listener.questions.tasks.hasWorked(userID)) {
			return connectionOfUser{connection, userID}, nil
		}
		_ = connection.Close()
	}
}

// readFromUser reads the content of a request. It then removes the read deadline, because the response of an
// LLM takes longer.
func readFromUser(writer http.ResponseWriter, request *http.Request) ([]byte, error) {
	connection := http.NewResponseController(writer)
	deadlineErr := connection.SetReadDeadline(time.Now().Add(timeOfReading))
	content, err := io.ReadAll(http.MaxBytesReader(writer, request.Body, longestQuestionBytes))
	return content, errors.Join(err, deadlineErr, connection.SetReadDeadline(time.Time{}))
}

func (questions *companyQuestions) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	// The client library must not repeat the request, because the response would be the same.
	refuse := func(status int, text string) {
		writer.Header().Set("X-Should-Retry", "false")
		http.Error(writer, text, status)
	}
	userID, err := userOf(request)
	if err != nil || !questions.mayAsk(userID) {
		refuse(http.StatusForbidden, "only administrators and the user who is logged in at the screen can ask questions")
		return
	}
	question, err := readFromUser(writer, request)
	if err != nil {
		refuse(http.StatusBadRequest, "the question is incomplete or too long")
		return
	}
	request.Body = io.NopCloser(bytes.NewReader(question))
	membership, err := company.ReadMembership(companyPath(questions.invocation))
	if err != nil {
		refuse(http.StatusServiceUnavailable, "this computer is not connected to a company")
		return
	}
	address, err := url.Parse(membership.Server)
	if err != nil {
		refuse(http.StatusServiceUnavailable, "the file with the connection to your company does not contain a valid server address")
		return
	}
	if !questions.questions.isNextAllowed(time.Now(), mostQuestionsPerHour) {
		refuse(http.StatusTooManyRequests, "this computer has already sent "+strconv.Itoa(mostQuestionsPerHour)+" requests to Claude or ChatGPT in the last hour")
		return
	}
	proxy := httputil.ReverseProxy{
		Transport: newCompanyClient(questions.invocation, membership).HTTP.Transport,
		Rewrite: func(passed *httputil.ProxyRequest) {
			passed.SetURL(address)
			passed.Out.Header = http.Header{}
			for _, name := range []string{"Content-Type", "Anthropic-Version", "Anthropic-Beta"} {
				passed.Out.Header[name] = passed.In.Header.Values(name)
			}
			passed.Out.Header.Set("Authorization", "Bearer "+membership.Token)
		},
		ErrorHandler: func(_ http.ResponseWriter, _ *http.Request, _ error) {
			refuse(http.StatusBadGateway, "the server of your company is not responding")
		},
	}
	proxy.ServeHTTP(writer, request)
}
