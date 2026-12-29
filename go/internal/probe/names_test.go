package probe

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"
)

// recordedLookup returns the names in a table and records the requested addresses.
type recordedLookup struct {
	mutex sync.Mutex
	names map[string]string
	asked []string
	err   error
}

func (lookup *recordedLookup) look(_ context.Context, address string) ([]string, error) {
	lookup.mutex.Lock()
	defer lookup.mutex.Unlock()
	lookup.asked = append(lookup.asked, address)
	slices.Sort(lookup.asked)
	if lookup.err != nil {
		return nil, lookup.err
	}
	if name, isKnown := lookup.names[address]; isKnown {
		return []string{name}, nil
	}
	return nil, &net.DNSError{Err: "no such host", Name: address, IsNotFound: true}
}

func TestRouterNamesAreKeptInAFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "names", "routers.json")
	lookup := &recordedLookup{names: map[string]string{
		"192.0.2.1": "ae1.router.example.net.",
		// This name contains a control sequence for the terminal.
		"192.0.2.2": "bad\x1b[2Jname.example.net.",
	}}
	names := RouterNames{Path: path, Lookup: lookup.look}
	now := time.Unix(1_797_780_000, 0)
	addresses := []string{"192.0.2.1", "192.0.2.2", "192.0.2.3"}
	want := map[string]string{"192.0.2.1": "ae1.router.example.net"}
	for _, step := range []struct {
		after     time.Duration
		wantAsked []string
	}{
		{after: 0, wantAsked: addresses},
		{after: 23 * time.Hour, wantAsked: nil},
		// The result for an address without a name expires after a day.
		{after: 25 * time.Hour, wantAsked: []string{"192.0.2.3"}},
		{after: 8 * 24 * time.Hour, wantAsked: addresses},
	} {
		lookup.asked = nil
		got := names.Find(t.Context(), addresses, now.Add(step.after))
		if !reflect.DeepEqual(got, want) || !slices.Equal(lookup.asked, step.wantAsked) {
			t.Errorf("after %v: got the names %q and lookups of %q, want %q and %q", step.after, got, lookup.asked, want, step.wantAsked)
		}
	}
	if err := os.WriteFile(path, []byte("{"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := names.Find(t.Context(), addresses, now); !reflect.DeepEqual(got, want) {
		t.Errorf("with an incomplete file: got %q, want %q", got, want)
	}
}

func TestRouterNamesDoNotAskASilentServerEachTime(t *testing.T) {
	lookup := &recordedLookup{err: errors.New("timeout")}
	names := RouterNames{Path: filepath.Join(t.TempDir(), "routers.json"), Lookup: lookup.look}
	now := time.Unix(1_797_780_000, 0)
	for _, after := range []time.Duration{0, 5 * time.Minute, 11 * time.Minute} {
		if got := names.Find(t.Context(), []string{"192.0.2.1"}, now.Add(after)); len(got) > 0 {
			t.Errorf("got the names %q, want none", got)
		}
	}
	if len(lookup.asked) != 2 {
		t.Errorf("asked %d times, want 2", len(lookup.asked))
	}
}

func TestDomainOfName(t *testing.T) {
	for name, want := range map[string]string{
		"81.212.204.69.static.turktelekom.com.tr": "turktelekom.com.tr",
		"ae1.Router.example.NET":                  "example.net",
		"fritz.box":                               "fritz.box",
		"router":                                  "router",
	} {
		if got := DomainOfName(name); got != want {
			t.Errorf("the domain of %q is %q, want %q", name, got, want)
		}
	}
}
