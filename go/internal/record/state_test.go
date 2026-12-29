package record

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"deriba/internal/link"
	"deriba/internal/sampler"
)

func restored(t *testing.T, builder *Builder) *Builder {
	t.Helper()
	text, err := json.Marshal(builder)
	if err != nil {
		t.Fatal(err)
	}
	var copied Builder
	err = json.Unmarshal(text, &copied)
	if err != nil {
		t.Fatal(err)
	}
	return &copied
}

// TestTheStateHasTheFormOfItsVersion fails if the JSON form changes. StateVersion must then change as well,
// because the new version of Deriba would misinterpret existing files.
func TestTheStateHasTheFormOfItsVersion(t *testing.T) {
	story := newStory(t, "a")
	story.changeNetwork(sampler.Network{IPv4: "IPv4 through en0"})
	story.play("a ....", "a/1 .xx.")
	story.builder.AddLink(story.now, link.Sample{InterfaceName: "en0", Throughput: link.Throughput{ReceivedBitsPerSecond: 1000, SentBitsPerSecond: 500}})
	story.builder.Add(sampler.RouteLength{
		TargetIdentifier:     "a",
		At:                   story.now,
		RouterCount:          1,
		DestinationHopNumber: 2,
	})
	story.play("a xxxb")
	story.addPing("a", story.now.Add(time.Second), 'n')
	story.changeNetwork(sampler.Network{})
	got, err := json.MarshalIndent(story.builder, "", "\t")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join("testdata", fmt.Sprintf("state_%d.json", StateVersion))
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got)+"\n" != string(want) {
		t.Errorf("the state differs from %s. Increase StateVersion and add a file for the new version. The state is now\n%s", path, got)
	}
}

func TestAnInvalidStateIsAnError(t *testing.T) {
	var builder Builder
	err := json.Unmarshal([]byte(`{"targets": 1}`), &builder)
	if err == nil {
		t.Error("the state was accepted")
	}
}
