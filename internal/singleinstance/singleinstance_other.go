//go:build !windows

package singleinstance

func CheckOrCreate(name string) bool {
	return true
}

func Check(name string) bool {
	return false
}

func FormatError(code uint32) string {
	return "singleinstance not supported on this platform"
}
