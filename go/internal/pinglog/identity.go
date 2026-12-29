package pinglog

import "fmt"

// ResultIdentity returns a text that identifies a result, or an empty text if the record is not a result. The
// recorder uses it to determine which results the log already contains. The text does not cover all fields,
// because other versions of Deriba can add fields.
func ResultIdentity(record Record) string {
	switch record := record.(type) {
	case *MinuteRecord:
		return fmt.Sprintf("minute %d", record.StartUnixSeconds)
	case *SilenceRecord:
		end := "now"
		if record.EndedUnixSeconds != nil {
			end = fmt.Sprintf("%.3f", *record.EndedUnixSeconds)
		}
		return fmt.Sprintf("silence of %s from %.3f until %s", record.TargetIdentifier, record.StartedUnixSeconds, end)
	case *PauseRecord:
		return fmt.Sprintf("pause from %.3f until %.3f", record.StartedUnixSeconds, record.EndedUnixSeconds)
	case *ClockSetBackRecord:
		return fmt.Sprintf("clock set back from %.3f to %.3f", record.FromUnixSeconds, record.ToUnixSeconds)
	case *NetworkRecord:
		return fmt.Sprintf("network at %.3f", record.UnixSeconds)
	case *RouteRecord:
		return fmt.Sprintf("route to %s at %.3f", record.TargetIdentifier, record.UnixSeconds)
	}
	return ""
}
