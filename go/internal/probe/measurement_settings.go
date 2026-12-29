package probe

import "cmp"

// MeasurementSettings returns the settings that determine what the pings to a target measure, such as the TCP
// port. It omits empty values and the parts of a URL that can be secret. The result is empty for an unknown
// probe type.
func MeasurementSettings(probeTypeName string, probeSettings Settings, targetSettings Settings) map[string]string {
	selected := map[string]string{}
	description, err := DescribeType(probeTypeName)
	if err != nil {
		return selected
	}
	settings := probeSettings.overlaidWith(targetSettings)
	for _, setting := range description.Settings {
		value := cmp.Or(settings[setting.Name], setting.DefaultValue)
		if setting.selectsMeasurement && value != "" {
			selected[setting.Name] = withoutSecrets(value)
		}
	}
	return selected
}
