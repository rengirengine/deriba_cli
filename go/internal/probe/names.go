package probe

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"deriba/internal/safefile"

	"golang.org/x/net/publicsuffix"
)

// NameLookup has the signature of net.Resolver.LookupAddr.
type NameLookup func(ctx context.Context, address string) ([]string, error)

// RouterNames looks up the names of routers with reverse DNS. These names usually contain the domain of the
// provider. A file stores the results, because the commands and the app request the same routes repeatedly.
type RouterNames struct {
	// Path is the file with the stored results.
	Path string
	// Lookup defaults to the resolver of the system.
	Lookup NameLookup
}

const (
	// nameLookupTimeout limits the lookups for a whole route.
	nameLookupTimeout = 2 * time.Second
	// Names of routers rarely change.
	keptName = 7 * 24 * time.Hour
	// An address without a name can receive one.
	keptMissingName = 24 * time.Hour
	// After a failed lookup, the commands must not wait for the DNS server each time.
	keptFailedLookup = 10 * time.Minute
)

// knownName is a stored result. Name is empty for an address without a name.
type knownName struct {
	Name             string `json:"name"`
	UntilUnixSeconds int64  `json:"until_unix_seconds"`
}

// validHostName rejects names with other characters. The owner of an address chooses its name, which could
// contain control characters for the terminal.
var validHostName = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9._-]{0,251}[A-Za-z0-9_])?$`)

// Find returns the names of the addresses that have one. It returns after nameLookupTimeout at the latest,
// with the names that are known by then.
func (names RouterNames) Find(ctx context.Context, addresses []string, now time.Time) map[string]string {
	known := names.read()
	found := map[string]string{}
	var unknown []string
	for _, address := range addresses {
		answer, isKnown := known[address]
		switch {
		case !isKnown || now.Unix() >= answer.UntilUnixSeconds:
			unknown = append(unknown, address)
		case answer.Name != "":
			found[address] = answer.Name
		}
	}
	if len(unknown) == 0 {
		return found
	}
	for address, answer := range names.look(ctx, unknown, now) {
		known[address] = answer
		if answer.Name != "" {
			found[address] = answer.Name
		}
	}
	for address, answer := range known {
		if now.Unix() >= answer.UntilUnixSeconds {
			delete(known, address)
		}
	}
	names.write(known)
	return found
}

// look requests the names of all addresses in parallel.
func (names RouterNames) look(ctx context.Context, addresses []string, now time.Time) map[string]knownName {
	lookup := names.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver.LookupAddr
	}
	ctx, cancel := context.WithTimeout(ctx, nameLookupTimeout)
	defer cancel()
	answers := map[string]knownName{}
	var mutex sync.Mutex
	var group sync.WaitGroup
	for _, address := range addresses {
		group.Go(func() {
			hostNames, err := lookup(ctx, address)
			answer := knownName{UntilUnixSeconds: now.Add(keptFailedLookup).Unix()}
			var problem *net.DNSError
			switch {
			case err == nil && len(hostNames) > 0:
				answer.UntilUnixSeconds = now.Add(keptName).Unix()
				name := strings.TrimSuffix(hostNames[0], ".")
				if validHostName.MatchString(name) {
					answer.Name = name
				}
			case err == nil || errors.As(err, &problem) && problem.IsNotFound:
				answer.UntilUnixSeconds = now.Add(keptMissingName).Unix()
			}
			mutex.Lock()
			defer mutex.Unlock()
			answers[address] = answer
		})
	}
	group.Wait()
	return answers
}

// read returns an empty map if the file does not exist or is not complete.
func (names RouterNames) read() map[string]knownName {
	known := map[string]knownName{}
	content, err := os.ReadFile(names.Path)
	if err != nil || json.Unmarshal(content, &known) != nil || known == nil {
		return map[string]knownName{}
	}
	return known
}

// write ignores errors. The next command looks up the names again.
func (names RouterNames) write(known map[string]knownName) {
	content, err := json.Marshal(known)
	if err != nil || os.MkdirAll(filepath.Dir(names.Path), 0o755) != nil {
		return
	}
	_ = safefile.Sync(safefile.Skip).CreateFile(names.Path, content)
}

// DomainOfName returns the registered domain of a host name, such as "example.co.uk" for
// "ae1.router.example.co.uk".
func DomainOfName(name string) string {
	domain, err := publicsuffix.EffectiveTLDPlusOne(strings.ToLower(name))
	if err != nil {
		return name
	}
	return domain
}
