package main

// This file forwards requests from `deriba agents serve` to the company server. If the recorder runs for all
// users, it adds the token of the Mac, which the users cannot read.

import (
	"encoding/json"
	"errors"
	"net/http"
	"os/user"
	"strconv"
	"sync"
	"time"

	"deriba/internal/company"
)

const (
	// mostTaskRequestsPerHour suffices for the requests and results of two users.
	mostTaskRequestsPerHour = 600
	// secondsAwayFromScreen is the delay until the next request of a user who is not at the screen.
	secondsAwayFromScreen = 60
)

// companyConnection reuses the client as long as the membership in the company does not change.
type companyConnection struct {
	invocation *invocation
	mutex      sync.Mutex
	membership company.Membership
	client     *company.Client
}

// open returns company.ErrNoMember if the computer does not belong to a company.
func (connection *companyConnection) open() (*company.Client, error) {
	membership, err := company.ReadMembership(companyPath(connection.invocation))
	if err != nil {
		return nil, err
	}
	connection.mutex.Lock()
	defer connection.mutex.Unlock()
	if connection.client == nil || connection.membership != membership {
		connection.membership, connection.client = membership, newCompanyClient(connection.invocation, membership)
	}
	return connection.client, nil
}

// companyTasks forwards requests for tasks and their results.
type companyTasks struct {
	connection companyConnection
	requests   hourlyLimit
	// workers contains the IDs of the users who have received a task since the start of the recorder.
	workers sync.Map
}

func (tasks *companyTasks) hasWorked(userID uint32) bool {
	_, hasWorked := tasks.workers.Load(userID)
	return hasWorked
}

func (tasks *companyTasks) addTo(routes *http.ServeMux) {
	routes.HandleFunc("POST "+company.PathOfNextTask, tasks.next)
	routes.HandleFunc("POST /mac/tasks/{id}/result", tasks.end)
}

// next requests the next task. Tasks are intended for the Mac, so only the user who is logged in at the
// screen receives one. Other users can only ask whether their current task was stopped.
func (tasks *companyTasks) next(writer http.ResponseWriter, request *http.Request) {
	var question company.TaskQuestion
	client, isPossible := tasks.prepare(writer, request, &question)
	if !isPossible {
		return
	}
	userID, userErr := userOf(request)
	account, err := user.LookupId(request.RemoteAddr)
	if err != nil || userErr != nil {
		refuseTask(writer, http.StatusForbidden, "this user does not have an account on this Mac")
		return
	}
	person, isThere := systemPlaceOfMac().personAtScreen()
	isAtScreen := isThere && strconv.Itoa(person) == request.RemoteAddr
	if question.Running == "" && !isAtScreen {
		_ = json.NewEncoder(writer).Encode(company.TaskReply{NextSeconds: secondsAwayFromScreen})
		return
	}
	// Overwrite the name, so that a user cannot impersonate another one.
	question.User = account.Username
	reply, err := client.NextTask(request.Context(), question)
	if reply.Task != nil {
		tasks.workers.Store(userID, true)
	}
	answerWith(writer, reply, err)
}

func (tasks *companyTasks) end(writer http.ResponseWriter, request *http.Request) {
	var result company.TaskResult
	client, isPossible := tasks.prepare(writer, request, &result)
	if isPossible {
		answerWith(writer, struct{}{}, client.EndTask(request.Context(), request.PathValue("id"), result))
	}
}

// prepare decodes the request. If it returns false, it has already sent an error response.
func (tasks *companyTasks) prepare(writer http.ResponseWriter, request *http.Request, content any) (*company.Client, bool) {
	text, err := readFromUser(writer, request)
	if err != nil || json.Unmarshal(text, content) != nil {
		refuseTask(writer, http.StatusBadRequest, "the request is incomplete or too long")
		return nil, false
	}
	if !tasks.requests.isNextAllowed(time.Now(), mostTaskRequestsPerHour) {
		refuseTask(writer, http.StatusTooManyRequests, "this computer has already sent "+strconv.Itoa(mostTaskRequestsPerHour)+" requests for tasks in the last hour")
		return nil, false
	}
	client, err := tasks.connection.open()
	if err != nil {
		answerWith(writer, nil, err)
		return nil, false
	}
	return client, true
}

func answerWith(writer http.ResponseWriter, reply any, err error) {
	switch {
	case err == nil:
		_ = json.NewEncoder(writer).Encode(reply)
	case errors.Is(err, company.ErrNoMember), errors.Is(err, company.ErrRemoved):
		refuseTask(writer, http.StatusUnauthorized, company.ErrRemoved.Error())
	default:
		refuseTask(writer, http.StatusBadGateway, err.Error())
	}
}

// refuseTask uses the same error format as the company server.
func refuseTask(writer http.ResponseWriter, status int, text string) {
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(map[string]string{"detail": text})
}
