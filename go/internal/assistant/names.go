package assistant

import (
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"deriba/internal/system"
)

// Names replaces names and addresses of the network with placeholders such as "[VPN 1]", so that they do not
// leave the computer. It restores them in the answer.
type Names struct {
	// The tools of `deriba mcp` can run concurrently.
	mutex  sync.Mutex
	covers []cover
	counts map[string]int
}

type cover struct{ value, placeholder string }

// shortestName is the minimum length of a name that Hide accepts. Shorter names could be part of normal
// words.
const shortestName = 3

// Hide adds a name to replace, regardless of upper and lower case. kind is the word in the placeholder, such
// as "VPN" or "server".
func (names *Names) Hide(kind string, value string) {
	names.mutex.Lock()
	defer names.mutex.Unlock()
	isCovered := slices.ContainsFunc(names.covers, func(cover cover) bool { return cover.value == value })
	if len(value) < shortestName || isCovered {
		return
	}
	names.placeholder(kind, value)
	// Replace long names first, because they can contain shorter ones.
	slices.SortStableFunc(names.covers, func(one cover, other cover) int { return len(other.value) - len(one.value) })
}

func (names *Names) placeholder(kind string, value string) string {
	for _, cover := range names.covers {
		if cover.value == value {
			return cover.placeholder
		}
	}
	if names.counts == nil {
		names.counts = map[string]int{}
	}
	names.counts[kind]++
	placeholder := fmt.Sprintf("[%s %d]", kind, names.counts[kind])
	names.covers = append(names.covers, cover{value: value, placeholder: placeholder})
	return placeholder
}

// possibleAddress matches candidates for IP addresses and MAC addresses. isAddress checks them.
var possibleAddress = regexp.MustCompile(`\b[0-9A-Fa-f]{2}(?:-[0-9A-Fa-f]{2}){5}\b|[0-9A-Fa-f]*[:.][0-9A-Fa-f:.]*[0-9A-Fa-f:]`)

// Cover replaces the hidden names and all addresses except those of public DNS servers.
func (names *Names) Cover(text string) string {
	names.mutex.Lock()
	defer names.mutex.Unlock()
	text = names.apply(text, func(value string) bool { return !isAddress(value) })
	// Replace complete addresses first, because a hidden address can be the beginning of a longer one, such as
	// 2001:db8::1 and 2001:db8::1:7. The call of names.apply below replaces the hidden addresses that are
	// followed by other characters, such as 192.168.1.1.example.com.
	text = possibleAddress.ReplaceAllStringFunc(text, names.coverAddressIn)
	return names.apply(text, isAddress)
}

// coverAddressIn replaces the address in a match of possibleAddress. The match can also contain a colon after
// the address, and the end of a word with a colon before it, such as "ce:192.0.2.1:" in "device:192.0.2.1:".
func (names *Names) coverAddressIn(found string) string {
	withoutColon := strings.TrimSuffix(found, ":")
	_, withoutWord, _ := strings.Cut(found, ":")
	_, withoutBoth, _ := strings.Cut(withoutColon, ":")
	for _, address := range []string{found, withoutColon, withoutWord, withoutBoth} {
		if isAddress(address) {
			return strings.Replace(found, address, names.coverAddress(address), 1)
		}
	}
	// An IPv4 address can have a port, such as 192.0.2.1:443.
	parts := strings.Split(found, ":")
	for index, part := range parts {
		if isAddress(part) {
			parts[index] = names.coverAddress(part)
		}
	}
	covered := strings.Join(parts, ":")
	// The next sentence can follow without a space, such as "Can" in "192.0.2.1.Can".
	end := strings.LastIndex(found, ".")
	if covered == found && end > 0 {
		return names.coverAddressIn(found[:end]) + found[end:]
	}
	return covered
}

// coverAddress returns the address unchanged if it belongs to a public DNS server that is not hidden.
func (names *Names) coverAddress(address string) string {
	isHidden := slices.ContainsFunc(names.covers, func(cover cover) bool { return cover.value == address })
	if !isHidden && system.IsPublicNameServer(address) {
		return address
	}
	return names.placeholder("address", address)
}

func isAddress(text string) bool {
	_, addressErr := netip.ParseAddr(text)
	_, hardwareErr := net.ParseMAC(text)
	return addressErr == nil || hardwareErr == nil
}

// apply replaces the hidden values for which isSelected returns true.
func (names *Names) apply(text string, isSelected func(value string) bool) string {
	for _, cover := range names.covers {
		if isSelected(cover.value) {
			text = cover.apply(text)
		}
	}
	return text
}

// apply replaces a name where it is a whole word, regardless of upper and lower case. The pattern also
// matches existing placeholders in order to skip them, because a VPN can have the name "VPN".
func (cover cover) apply(text string) string {
	pattern := regexp.MustCompile(`\[\w+ \d+\]|(?i:` + regexp.QuoteMeta(cover.value) + `)`)
	var result strings.Builder
	end := 0
	for _, found := range pattern.FindAllStringIndex(text, -1) {
		before, _ := utf8.DecodeLastRuneInString(text[:found[0]])
		after, _ := utf8.DecodeRuneInString(text[found[1]:])
		isName := strings.EqualFold(text[found[0]:found[1]], cover.value)
		if !isName || isPartOfWord(before) || isPartOfWord(after) {
			continue
		}
		result.WriteString(text[end:found[0]] + cover.placeholder)
		end = found[1]
	}
	return result.String() + text[end:]
}

// isPartOfWord treats "_" as a letter, so that JSON field names such as vpn_is_connected remain unchanged.
func isPartOfWord(character rune) bool {
	return character != utf8.RuneError && (character == '_' || unicode.IsLetter(character) || unicode.IsDigit(character))
}

// valueOf returns the value of a placeholder. It does not replace placeholders within a longer text.
// Otherwise, a model could send a private name to a third party as part of a host name.
func (names *Names) valueOf(text string) string {
	names.mutex.Lock()
	defer names.mutex.Unlock()
	for _, cover := range names.covers {
		if cover.placeholder == text {
			return cover.value
		}
	}
	return text
}

// Restore replaces the placeholders in an answer with the original values.
func (names *Names) Restore(text string) string {
	names.mutex.Lock()
	defer names.mutex.Unlock()
	for _, cover := range names.covers {
		text = strings.ReplaceAll(text, cover.placeholder, cover.value)
	}
	return text
}
