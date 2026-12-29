package company

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"deriba/internal/repair"
)

func TestOnlyAPlainLinkIsAccepted(t *testing.T) {
	server, code, err := ParseLink(" https://deriba.example/join/ABCD-1234\n")
	if err != nil || server != "https://deriba.example" || code != "ABCD-1234" {
		t.Errorf("%q, %q, %v", server, code, err)
	}
	for _, link := range []string{
		"", "ABCD-1234", "http://deriba.example/join/A", "https://deriba.example/", "https://deriba.example/join/", "https://deriba.example/join/A/B",
		"https://deriba.example/x/join/A", "https://person:word@deriba.example/join/A", "https://deriba.example/join/A?next=x", "file:///join/A",
	} {
		_, _, err = ParseLink(link)
		if err == nil {
			t.Errorf("%q is accepted", link)
		}
	}
}

// addressOf returns the URL of the test server with a host name that DNS cannot resolve, and the IP address
// of the server.
func addressOf(t *testing.T, server *httptest.Server) (name string, address string) {
	t.Helper()
	parsed, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	return "http://deriba.invalid:" + parsed.Port(), parsed.Hostname()
}

func TestABrokenNameServerDoesNotHideTheCompany(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Header.Get("Authorization") != "Bearer token" {
			writer.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = writer.Write([]byte(`{"company": "Example", "level": "ask", "never": ["disconnect_vpn"], "commands": [{"id": "1", "kind": "repair", "repair": "turn_off_proxy"}]}`))
	}))
	t.Cleanup(server.Close)
	name, address := addressOf(t, server)
	_, err := NewClient(name, "token", nil).Contact(context.Background(), Report{})
	if err == nil {
		t.Fatal("the name exists, so this test shows nothing")
	}
	reply, err := NewClient(name, "token", []string{"127.0.0.2", address}).Contact(context.Background(), Report{})
	if err != nil {
		t.Fatal(err)
	}
	if reply.Company != "Example" || reply.Level != repair.LevelAsk || len(reply.Never) != 1 || reply.Commands[0].Repair != repair.TurnOffProxy {
		t.Errorf("%+v", reply)
	}
	_, err = NewClient(server.URL, "other", nil).Contact(context.Background(), Report{})
	if !errors.Is(err, ErrRemoved) {
		t.Errorf("a removed computer gets %v", err)
	}
	client := NewClient(server.URL, "token", nil)
	_, err = client.Contact(context.Background(), Report{})
	if err != nil || len(client.Addresses()) != 1 || client.Addresses()[0] != address {
		t.Errorf("%v, %v", client.Addresses(), err)
	}
}

func TestTheTokenDoesNotFollowARedirect(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the other server got a request") }))
	t.Cleanup(other.Close)
	server := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusTemporaryRedirect))
	t.Cleanup(server.Close)
	_, err := NewClient(server.URL, "token", nil).Contact(context.Background(), Report{})
	if err == nil {
		t.Error("a redirect is no answer")
	}
}

func TestOnlyTheOwnerReadsTheToken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "new", "company.json")
	_, err := ReadMembership(path)
	if !errors.Is(err, ErrNoMember) {
		t.Errorf("a missing file gives %v", err)
	}
	membership := Membership{Server: "https://deriba.example", Token: "secret", Company: "Example", Salt: "salt"}
	err = membership.Write(path, nil)
	if err != nil {
		t.Fatal(err)
	}
	information, err := os.Stat(path)
	if err != nil || information.Mode().Perm() != 0o600 {
		t.Errorf("%v, %v", information.Mode(), err)
	}
	read, err := ReadMembership(path)
	if err != nil || read != membership {
		t.Errorf("%+v, %v", read, err)
	}
	err = os.WriteFile(path, []byte(`{"server": "x", "token": "sec`), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = ReadMembership(path)
	if err == nil || strings.Contains(err.Error(), "sec") {
		t.Errorf("a damaged file gives %v", err)
	}
}

func TestAKeyDoesNotShowTheTime(t *testing.T) {
	moment := time.Unix(1_798_300_000, 0)
	one, other := Membership{Salt: "one"}, Membership{Salt: "other"}
	if one.KeyOf(moment) != one.KeyOf(moment.Add(10*time.Second)) || one.KeyOf(moment) == other.KeyOf(moment) {
		t.Error("the keys do not fit")
	}
}

func TestOnlyTwoContactsInARowMakeAnOffice(t *testing.T) {
	at := func(hour int) time.Time { return time.Date(2026, 12, 28, hour, 0, 0, 0, time.UTC) }
	office, home := Reply{Company: "Example", WantsDetails: true}, Reply{Company: "Example"}
	var state State
	steps := []struct {
		hour  int
		reply Reply
		// private is the hour of the latest problem that must not be sent to the company.
		private      int
		mayHaveMoved bool
	}{
		{hour: 8, reply: home, private: 8},     // At home in the morning.
		{hour: 9, reply: office, private: 8},   // The time between home and office is private.
		{hour: 12, reply: office, private: 8},  // Two consecutive contacts from the office.
		{hour: 19, reply: home, private: 19},   // At home in the evening. The time since the contact at 12 is private as well.
		{hour: 33, reply: office, private: 32}, // At the office on the next morning.
		{hour: 34, reply: office, private: 32},
		{hour: 57, reply: office, private: 56, mayHaveMoved: true}, // There was no internet connection at home.
		{hour: 58, reply: office, private: 56},
	}
	for _, step := range steps {
		state = state.Learn(step.reply, at(step.hour), step.mayHaveMoved)
		if !state.IsPrivate(at(step.private)) || state.WantsDetails && state.IsPrivate(at(step.private+1)) {
			t.Errorf("at %d o'clock, the office began at %v", step.hour, time.Unix(state.OfficeSinceUnixSeconds, 0).UTC())
		}
	}
}

func TestTheStateIsReadOnlyFromANormalFile(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "state.json")
	err := State{Company: "Example"}.Write(path, nil)
	if err != nil || ReadState(path).Company != "Example" {
		t.Fatalf("%+v, %v", ReadState(path), err)
	}
	link, pipe := filepath.Join(directory, "link"), filepath.Join(directory, "pipe")
	err = errors.Join(os.Symlink(path, link), syscall.Mkfifo(pipe, 0o600))
	if err != nil {
		t.Fatal(err)
	}
	for _, strange := range []string{link, pipe, directory} {
		if state := ReadState(strange); state.Company != "" {
			t.Errorf("%s gives %+v", strange, state)
		}
	}
}

func TestTextsOfTheServerDoNotMoveTheCursor(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path == "/mac/join" {
			_, _ = writer.Write([]byte(`{"token": "t", "company": "Example\u001b[2J\r\n"}`))
			return
		}
		writer.WriteHeader(http.StatusConflict)
		_, _ = writer.Write([]byte(`{"detail": "No.\u001b]0;title\u0007"}`))
	}))
	t.Cleanup(server.Close)
	membership, _, err := Join(t.Context(), server.URL, "code", "", "machine", Computer{})
	if err != nil || membership.Company != "Example [2J" {
		t.Errorf("%q, %v", membership.Company, err)
	}
	_, err = NewClient(server.URL, "t", nil).Contact(t.Context(), Report{})
	if err == nil || err.Error() != "No. ]0;title" {
		t.Errorf("%q", err)
	}
}
