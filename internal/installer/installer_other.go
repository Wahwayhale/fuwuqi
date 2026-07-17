//go:build !windows

package installer

import "syscall"

func execProcAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{}
}

func checkRegistryKey(path string) bool {
	return false
}

func getRegistryValue(path, name string) string {
	return ""
}
