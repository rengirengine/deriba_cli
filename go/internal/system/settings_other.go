//go:build !linux

package system

func readSettingsOfLinux() (Settings, bool) { return Settings{}, false }
