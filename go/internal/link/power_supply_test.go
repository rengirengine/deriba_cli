package link

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTheComputerIsOnBattery(t *testing.T) {
	type supply map[string]string
	battery := func(status string) supply {
		return supply{"type": "Battery", "status": status}
	}
	charger := func(online string) supply {
		return supply{"type": "Mains", "online": online}
	}
	mouse := supply{"type": "Battery", "scope": "Device", "status": "Discharging"}
	cases := []struct {
		name     string
		supplies map[string]supply
		want     bool
	}{
		{"a server", nil, false},
		{"a laptop with its charger", map[string]supply{"AC": charger("1"), "BAT0": battery("Charging")}, false},
		{"a laptop without its charger", map[string]supply{"AC": charger("0"), "BAT0": battery("Discharging")}, true},
		{"a laptop with two batteries", map[string]supply{"BAT0": battery("Unknown"), "BAT1": battery("Discharging")}, true},
		{"a charger that is too weak", map[string]supply{"BAT0": battery("Discharging"), "usb": charger("1")}, false},
		{"a desktop with a wireless mouse", map[string]supply{"hidpp_battery_0": mouse}, false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			directory := t.TempDir()
			for supplyName, properties := range testCase.supplies {
				for property, value := range properties {
					path := filepath.Join(directory, supplyName, property)
					err := os.MkdirAll(filepath.Dir(path), 0o755)
					if err != nil {
						t.Fatal(err)
					}
					err = os.WriteFile(path, []byte(value+"\n"), 0o600)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			originalDirectory := powerSupplyDirectory
			t.Cleanup(func() { powerSupplyDirectory = originalDirectory })
			powerSupplyDirectory = directory
			if got := isOnBattery(); got != testCase.want {
				t.Errorf("on battery: %v, want %v", got, testCase.want)
			}
		})
	}
}
