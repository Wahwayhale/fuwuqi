//go:build !windows

package singleinstance

func CheckOrCreate(name string) bool {
	return true
}
