//go:build windows

package singleinstance

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	kernel32           = syscall.NewLazyDLL("kernel32.dll")
	procCreateMutex    = kernel32.NewProc("CreateMutexW")
	procGetLastError   = kernel32.NewProc("GetLastError")
	procFindWindowW    = syscall.NewLazyDLL("user32.dll").NewProc("FindWindowW")
	procSetForegroundWindow = syscall.NewLazyDLL("user32.dll").NewProc("SetForegroundWindow")
	procShowWindow     = syscall.NewLazyDLL("user32.dll").NewProc("ShowWindow")
	procIsIconic       = syscall.NewLazyDLL("user32.dll").NewProc("IsIconic")
)

const (
	ERROR_ALREADY_EXISTS = 183
	SW_RESTORE           = 9
)

// CheckOrCreate tries to create a named mutex. Returns true if this is the first instance.
func CheckOrCreate(name string) bool {
	mutexName, _ := syscall.UTF16PtrFromString("Global\\" + name)
	handle, _, _ := procCreateMutex.Call(
		0,
		1,
		uintptr(unsafe.Pointer(mutexName)),
	)
	if handle == 0 {
		return true
	}
	lastErr, _, _ := procGetLastError.Call()
	if lastErr == ERROR_ALREADY_EXISTS {
		// Another instance is already running
		// Try to bring its window to the foreground
		bringWindowToFront("HomeServ")
		return false
	}
	return true
}

func bringWindowToFront(windowTitle string) {
	title, _ := syscall.UTF16PtrFromString(windowTitle)
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(title)))
	if hwnd == 0 {
		return
	}
	// If window is minimized, restore it
	isIconic, _, _ := procIsIconic.Call(hwnd)
	if isIconic != 0 {
		procShowWindow.Call(hwnd, SW_RESTORE)
	}
	procSetForegroundWindow.Call(hwnd)
}

// Check checks if another instance is running without creating a mutex.
func Check(name string) bool {
	mutexName, _ := syscall.UTF16PtrFromString("Global\\" + name)
	handle, _, _ := procCreateMutex.Call(0, 1, uintptr(unsafe.Pointer(mutexName)))
	if handle == 0 {
		return false
	}
	lastErr, _, _ := procGetLastError.Call()
	return lastErr == ERROR_ALREADY_EXISTS
}

// FormatError formats a Windows error code.
func FormatError(code uint32) string {
	return fmt.Sprintf("Windows error code: %d", code)
}
