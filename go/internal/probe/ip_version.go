package probe

import (
	"net/netip"
	"strings"
)

// FixedIPVersion returns 4 or 6 if the probe always measures the target over this IP version. This applies if
// the measured server is an address or if the settings limit the probe to one version. Otherwise, for example
// with ipversion = auto, it returns 0. The argument settings combines the settings of the probe with those of
// the target. They can name another server than host.
func FixedIPVersion(probeTypeName string, settings Settings, host string) int {
	selectedType, err := lookupType(probeTypeName)
	if err != nil {
		return 0
	}
	target, err := selectedType.readTarget(settings, host)
	if err != nil {
		return 0
	}
	addressText, _, _ := strings.Cut(strings.Trim(strings.TrimSpace(target.lookupHost), "[]"), "%")
	address, err := netip.ParseAddr(addressText)
	switch {
	case err == nil && address.Unmap().Is4():
		return 4
	case err == nil:
		return 6
	case target.echo != nil && !target.echo.followsNetwork:
		return target.echo.ipVersion
	}
	return 0
}
