//go:build !windows

package autostart

import "errors"

func IsEnabled() bool {
	return false
}

func Enable() error {
	return errors.New("autostart not supported on this platform")
}

func Disable() error {
	return errors.New("autostart not supported on this platform")
}

func GetExeDir() string {
	return "."
}
