package replay

import (
	"reflect"
	"testing"

	"deriba/internal/config"
	"deriba/internal/monitor"
)

// The commands of Deriba find the pings of a target only if its description in the log matches the
// configuration.
func TestTheConfigurationDescribesTheTargetsOfTheLog(t *testing.T) {
	configuration, err := config.Parse("deriba.conf", []byte(Configuration(t.TempDir())), config.LoadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := monitor.NewPlan(configuration).Targets
	if want := targetDocuments(); !reflect.DeepEqual(got, want) {
		t.Errorf("the configuration describes the targets\n%+v\nwant\n%+v", got, want)
	}
}
