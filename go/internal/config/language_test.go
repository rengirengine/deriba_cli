package config

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const inheritanceConfig = `
*** Probes ***
+ ICMP
+ TCPPing
+ DNS

*** Alerts ***
to = ops@example.org
from = deriba@example.org
+ bigloss
type = loss
pattern = >50%
+ slow
type = rtt
pattern = >100
edgetrigger = yes

*** Targets ***
probe = ICMP
menu = Top
title = Root
alerts = bigloss

+ Web
menu = Web servers
probe = TCPPing
port = 8080
remark = not inherited

++ A
host = a.example
title = Server A

++ B
host = b.example
port = 443
alerts = slow, bigloss

+++ B1
host = b1.example

+ Dns
probe = DNS
lookup = example.org

++ Resolver
host = 192.0.2.53
`

func TestInheritanceFollowsSmokePingRules(t *testing.T) {
	c := parse(t, inheritanceConfig)
	a := target(t, c, "Web.A")
	if a.ProbeName != "TCPPing" || a.effective["port"].Value != "8080" || a.Title != "Server A" {
		t.Fatalf("Web.A: probe %q port %+v title %q", a.ProbeName, a.effective["port"], a.Title)
	}
	if !reflect.DeepEqual(a.AlertNames, []string{"bigloss"}) {
		t.Fatalf("Web.A alerts %v", a.AlertNames)
	}
	b1 := target(t, c, "Web.B.B1")
	if b1.effective["port"].Value != "443" || b1.effective["port"].inheritedFrom != "Web.B" || !reflect.DeepEqual(b1.AlertNames, []string{"slow", "bigloss"}) {
		t.Fatalf("Web.B.B1: port %+v alerts %v", b1.effective["port"], b1.AlertNames)
	}
	web := target(t, c, "Web")
	if web.IsMeasured() || web.Title != "Web" {
		t.Fatalf("Web must be a group: %+v", web)
	}
	resolver := target(t, c, "Dns.Resolver")
	if resolver.ProbeName != "DNS" || resolver.effective["lookup"].Value != "example.org" {
		t.Fatalf("Dns.Resolver: %+v", resolver.effective)
	}
	if _, has := resolver.effective["port"]; has {
		t.Fatal("TCPPing's port must not leak into a DNS target from another branch")
	}
	if got := c.Alerts.Definitions["slow"]; !got.EdgeTrigger || got.Type != "rtt" {
		t.Fatalf("slow: %+v", got)
	}
	var names []string
	for _, ts := range c.MeasuredTargets() {
		names = append(names, ts.Identifier)
	}
	if strings.Join(names, " ") != "Web.A Web.B Web.B.B1 Dns.Resolver" {
		t.Fatalf("measured targets in config order: %v", names)
	}
	if got := c.TargetsOfProbe("TCPPing"); len(got) != 3 {
		t.Fatalf("TCPPing targets: %d", len(got))
	}
}

func TestSubprobesReplaceTheirParent(t *testing.T) {
	c := parse(t, `
*** Probes ***
+ ICMP
packetsize = 100
++ ICMPFast
timeout = 1
++ ICMPBig
packetsize = 1000

*** Targets ***
probe = ICMPFast
+ A
host = 192.0.2.1
+ B
host = 192.0.2.2
probe = ICMPBig
`)
	if _, exists := c.Probes["ICMP"]; exists {
		t.Fatal("a probe with subprobes must not itself be usable")
	}
	fast, big := c.Probes["ICMPFast"], c.Probes["ICMPBig"]
	if fast.Type != "ICMP" || fast.Settings["timeout"].Value != "1" || fast.Settings["packetsize"].Value != "100" {
		t.Fatalf("ICMPFast: %+v", fast)
	}
	if fast.Settings["packetsize"].origin != OriginKindInherited {
		t.Fatalf("packetsize provenance: %+v", fast.Settings["packetsize"])
	}
	if _, isSet := big.Settings["timeout"]; isSet || big.Settings["packetsize"].Value != "1000" {
		t.Fatalf("ICMPBig: %+v", big)
	}
	err := parseError(t, `
*** Probes ***
+ ICMP
++ ICMPFast
*** Targets ***
probe = ICMP
+ A
host = x
`, LoadOptions{})
	if !strings.Contains(err.Error(), "targets cannot use the probe ICMP directly") || !strings.Contains(err.Error(), "ICMPFast") {
		t.Fatalf("err = %v", err)
	}
}

// As in SmokePing, the first # of a line begins a comment, even after a value or a directive. In a
// continuation line, however, # is part of the value. A backslash inside a comment does not continue the
// line.
func TestCommentsFollowSmokePingRules(t *testing.T) {
	c := parse(t, "@define ROUTER 192.0.2.9 # the core router\n"+
		"*** Targets *** # the measured hosts\n"+
		"  # an indented comment\n"+
		"+ A # the first target\n"+
		"host = 192.0.2.1#without a space before the #\n"+
		"title = first part \\\n"+
		"         second part \\\n"+
		"third\n"+
		"+ B\n"+
		"host = 192.0.2.2 \t # core router\n"+
		"title = Rack #3 \t \n"+
		"+ C\n"+
		"host = ROUTER\n"+
		"title = before the comment # a backslash here does not continue the line \\\n"+
		"+ D\n"+
		"host = 192.0.2.4\n"+
		"title = continued \\\n"+
		"  # in the continuation line\n")
	wantTargets := []struct{ identifier, host, title string }{
		{"A", "192.0.2.1", "first part second part third"},
		{"B", "192.0.2.2", "Rack"},
		{"C", "192.0.2.9", "before the comment"},
		{"D", "192.0.2.4", "continued # in the continuation line"},
	}
	for _, want := range wantTargets {
		got := target(t, c, want.identifier)
		if got.Host != want.host || got.Title != want.title {
			t.Errorf("target %s: host %q and title %q, want %q and %q", want.identifier, got.Host, got.Title, want.host, want.title)
		}
	}
	if len(c.Warnings) > 0 {
		t.Fatalf("warnings: %v", c.Warnings)
	}
}

// A # inside quotes also begins a comment, which leaves the quote unterminated. The error explains this.
func TestCommentInsideQuotesIsExplained(t *testing.T) {
	raw, err := parseRaw("test.conf", []byte("*** Presentation ***\n+ detail\n\"Last 3 Hours\" 3h # three hours\n"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if cells := raw.sections[0].children[0].rows[0].cells; !slices.Equal(cells, []string{"Last 3 Hours", "3h"}) {
		t.Fatalf("cells %q", cells)
	}
	err = parseError(t, "*** Presentation ***\n+ detail\n\"Rack #3\" 3h\n", LoadOptions{})
	want := `test.conf:3: the closing quotation mark (") is missing in the line "\"Rack". Deriba ignores the text after #, even between quotation marks`
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error:\n%v\nwant:\n%s", err, want)
	}
}

// SmokePing replaces the backslash and the line break with a space, so entries of a continued list remain
// separated.
func TestContinuedLinesAreJoinedWithOneSpace(t *testing.T) {
	c := parse(t, "*** Targets ***\n"+
		"+ A\n"+
		"host = 192.0.2.1\n"+
		"title = no space before\\\n"+
		"the backslash\n"+
		"+ B\n"+
		"host = 192.0.2.2\n"+
		"title = spaces before \t \\\n"+
		"  \t and after \t \n"+
		"+ M\n"+
		"host = /A\\\n"+
		"       /B\n")
	if got := target(t, c, "A").Title; got != "no space before the backslash" {
		t.Fatalf("continued title %q", got)
	}
	if got := target(t, c, "B").Title; got != "spaces before and after" {
		t.Fatalf("continued title %q", got)
	}
	if got := target(t, c, "M").multihostMembers; !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("multihost members %q, want A and B", got)
	}
}

// SmokePing allows any whitespace between the name and the text of @define.
func TestDefineAcceptsTabs(t *testing.T) {
	c := parse(t, "@define\tANYCAST\t1.1.1.1\n*** Targets ***\n+ Cloudflare\nhost = ANYCAST\n")
	if host := target(t, c, "Cloudflare").Host; host != "1.1.1.1" {
		t.Fatalf("@define with tabs not applied: %q", host)
	}
	err := parseError(t, "@defined X y\n*** Targets ***\n", LoadOptions{})
	if !strings.Contains(err.Error(), `unknown directive "@defined"`) {
		t.Fatalf("error for @defined: %v", err)
	}
}

func TestIncludeAndDefine(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "sub"), 0o755)
	files := map[string]string{
		"main.conf":        "@define ANYCAST 1.1.1.1\n*** Targets ***\n@include sub/targets.conf\n",
		"sub/targets.conf": "+ Internet\n@include more.conf\n",
		"sub/more.conf":    "++ Cloudflare\nhost = ANYCAST\n",
	}
	for name, content := range files {
		os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644)
	}
	c, err := Load(filepath.Join(dir, "main.conf"), LoadOptions{DefaultDataDirectory: "/d"})
	if err != nil {
		t.Fatal(err)
	}
	cf := target(t, c, "Internet.Cloudflare")
	if cf.Host != "1.1.1.1" {
		t.Fatalf("@define not applied: %q", cf.Host)
	}
	if cf.effective["host"].position.File != filepath.Join(dir, "sub", "more.conf") || cf.effective["host"].position.Line != 2 {
		t.Fatalf("position inside an include: %+v", cf.effective["host"].position)
	}
	raw, err := parseRaw(filepath.Join(dir, "main.conf"), []byte(files["main.conf"]), os.ReadFile)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.files) != 3 {
		t.Fatalf("files read: %v", raw.files)
	}
	// Include cycles and missing files are reported at the line of the @include directive.
	os.WriteFile(filepath.Join(dir, "loop.conf"), []byte("*** Targets ***\n@include loop2.conf\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "loop2.conf"), []byte("@include loop.conf\n"), 0o644)
	if _, err := Load(filepath.Join(dir, "loop.conf"), LoadOptions{}); err == nil || !strings.Contains(err.Error(), "includes itself") {
		t.Fatalf("include cycle: %v", err)
	}
	os.WriteFile(filepath.Join(dir, "missing.conf"), []byte("\n\n@include nowhere.conf\n"), 0o644)
	if _, err := Load(filepath.Join(dir, "missing.conf"), LoadOptions{}); err == nil || !strings.Contains(err.Error(), "missing.conf:3") {
		t.Fatalf("missing include: %v", err)
	}
}

func TestTableCellsWithQuotes(t *testing.T) {
	raw, err := parseRaw("test.conf", []byte(`
*** Presentation ***
+ detail
"Last 3 Hours"    3h
'Single quoted'   30h
"Say \"hi\""      1w
plain             1y
`), nil)
	if err != nil {
		t.Fatal(err)
	}
	rows := raw.sections[0].children[0].rows
	var labels []string
	for _, row := range rows {
		labels = append(labels, row.cells[0])
	}
	if strings.Join(labels, "|") != `Last 3 Hours|Single quoted|Say "hi"|plain` || rows[3].cells[1] != "1y" {
		t.Fatalf("rows %+v", rows)
	}
}

func FuzzRawGrammarRoundTrip(f *testing.F) {
	seed, _ := os.ReadFile(filepath.Join("..", "..", "..", "tests", "fixtures", "smokeping-config.dist"))
	f.Add(string(seed))
	f.Add(inheritanceConfig)
	f.Add("*** Presentation ***\n+ detail\n\"a = b\" '+x' \"\" @y # comment\n")
	// The formatted tree must keep this # on a continuation line, because it would begin a comment elsewhere.
	f.Add("*** Targets ***\n+ A\ntitle = x \\\n#y\n*** Presentation ***\n+ detail\na \\\n\"#b\" #c\n")
	f.Fuzz(func(t *testing.T, source string) {
		load := func(string) ([]byte, error) { return nil, os.ErrNotExist }
		first, err := parseRaw("fuzz.conf", []byte(source), load)
		if err != nil {
			return
		}
		formatted := first.format()
		second, err := parseRaw("fuzz.conf", []byte(formatted), load)
		if err != nil {
			t.Fatalf("own output does not parse: %v\n--- output:\n%s", err, formatted)
		}
		if !first.equalIgnoringPositions(second) {
			t.Fatalf("round trip changed the tree\n--- formatted:\n%s", formatted)
		}
		// Parse must not panic on any input.
		Parse("fuzz.conf", []byte(source), LoadOptions{DefaultDataDirectory: "/d", ReadFile: load})
	})
}
