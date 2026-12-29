package link

import "context"

// Reading describes the current state of the computer. Unknown values are nil.
type Reading struct {
	// IsWiFiInterface is true for a Wi-Fi interface, even if it is not connected to a network.
	IsWiFiInterface *bool
	// WiFi is also nil if the interface is not connected over Wi-Fi.
	WiFi *WiFi
	// IsSavingEnergy is true while the computer runs on battery power or in the Low Power Mode of macOS.
	IsSavingEnergy *bool
}

// ReadWiFi returns nil if the interface is not a Wi-Fi interface or is not connected to a network (see
// ReadComputer).
func ReadWiFi(ctx context.Context, interfaceName string, helperProgram string) (*WiFi, error) {
	reading, err := ReadComputer(ctx, interfaceName, helperProgram)
	return reading.WiFi, err
}
