package tray

import (
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"
)

var (
	kernel32                  = syscall.NewLazyDLL("kernel32.dll")
	user32                    = syscall.NewLazyDLL("user32.dll")
	procGetModuleHandleW      = kernel32.NewProc("GetModuleHandleW")
	procGetCurrentThreadId    = kernel32.NewProc("GetCurrentThreadId")
	procCreatePopupMenu       = user32.NewProc("CreatePopupMenu")
	procAppendMenuW           = user32.NewProc("AppendMenuW")
	procCreateWindowExW       = user32.NewProc("CreateWindowExW")
	procDefWindowProcW        = user32.NewProc("DefWindowProcW")
	procRegisterClassExW      = user32.NewProc("RegisterClassExW")
	procLoadCursorW           = user32.NewProc("LoadCursorW")
	procShowWindow            = user32.NewProc("ShowWindow")
	procUpdateWindow          = user32.NewProc("UpdateWindow")
	procGetMessageW           = user32.NewProc("GetMessageW")
	procTranslateMessage      = user32.NewProc("TranslateMessage")
	procDispatchMessageW      = user32.NewProc("DispatchMessageW")
	procPostQuitMessage       = user32.NewProc("PostQuitMessage")
	procPostThreadMessageW    = user32.NewProc("PostThreadMessageW")
	procSetForegroundWindow   = user32.NewProc("SetForegroundWindow")
	procDestroyWindow         = user32.NewProc("DestroyWindow")
	procPostMessageW          = user32.NewProc("PostMessageW")
	procShellNotifyIconW      = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
)

const (
	WM_COMMAND       = 0x0111
	WM_DESTROY       = 0x0002
	WM_QUIT          = 0x0012
	WM_APP           = 0x8000
	WM_TRAYICON      = WM_APP + 1
	WM_LBUTTONDBLCLK = 0x0203
	MF_STRING        = 0x0000
	MF_SEPARATOR     = 0x0800
	NIM_ADD          = 0x00000000
	NIM_DELETE       = 0x00000002
	NIF_MESSAGE      = 0x00000001
	NIF_ICON         = 0x00000002
	NIF_TIP          = 0x00000004
	WS_OVERLAPPED    = 0x00000000
	CW_USEDEFAULT    = ^0x7fffffff
	IDC_ARROW        = 32512
	SW_HIDE          = 0
)

type NOTIFYICONDATA struct {
	CbSize           uint32
	HWnd             syscall.Handle
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            syscall.Handle
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
}

type WNDCLASSEX struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   syscall.Handle
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     syscall.Handle
	HIcon         syscall.Handle
	HCursor       syscall.Handle
	HbrBackground syscall.Handle
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       syscall.Handle
}

type MenuItem struct {
	ID   int
	Text string
}

type Tray struct {
	hwnd      syscall.Handle
	menuItems []MenuItem
	nextID    int
	mu        sync.Mutex
	callbacks map[int]func()
	quit      chan struct{}
	quitOnce  sync.Once
	threadID  uint32
}

func NewTray(title string) *Tray {
	return &Tray{
		callbacks: make(map[int]func()),
		quit:      make(chan struct{}),
		nextID:    1000,
	}
}

func (t *Tray) AddItem(text string, callback func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	id := t.nextID
	t.nextID++
	t.menuItems = append(t.menuItems, MenuItem{ID: id, Text: text})
	t.callbacks[id] = callback
}

func (t *Tray) AddSeparator() {
	t.menuItems = append(t.menuItems, MenuItem{ID: 0, Text: ""})
}

var globalTray *Tray

func trayWndProc(hwnd syscall.Handle, msg uint32, wparam uintptr, lparam uintptr) uintptr {
	switch msg {
	case WM_COMMAND:
		id := int(wparam & 0xFFFF)
		if globalTray != nil {
			if cb, ok := globalTray.callbacks[id]; ok {
				go cb()
			}
		}
	case WM_TRAYICON:
		if lparam == WM_LBUTTONDBLCLK {
			if globalTray != nil {
				if cb, ok := globalTray.callbacks[1000]; ok {
					go cb()
				}
			}
		}
	}
	ret, _, _ := procDefWindowProcW.Call(
		uintptr(hwnd), uintptr(msg), wparam, lparam,
	)
	return ret
}

// Run creates the tray icon and window on the calling thread.
// It returns immediately. The calling thread must run a message loop
// (either via webview.Run() or Tray.RunMessageLoop()) to process tray events.
func (t *Tray) Run() error {
	globalTray = t

	// Capture the current thread ID so Quit() can post WM_QUIT to this thread
	tid, _, _ := procGetCurrentThreadId.Call()
	t.threadID = uint32(tid)

	hInstance, _, _ := procGetModuleHandleW.Call(0)

	className, _ := syscall.UTF16PtrFromString("HomeServTrayClass")
	cursor, _, _ := procLoadCursorW.Call(0, IDC_ARROW)

	wndClass := WNDCLASSEX{
		CbSize:        uint32(unsafe.Sizeof(WNDCLASSEX{})),
		LpfnWndProc:   syscall.Handle(syscall.NewCallback(trayWndProc)),
		HInstance:     syscall.Handle(hInstance),
		HCursor:       syscall.Handle(cursor),
		LpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wndClass)))

	windowName, _ := syscall.UTF16PtrFromString("HomeServ")
	hwnd, _, _ := procCreateWindowExW.Call(
		0, uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(windowName)),
		WS_OVERLAPPED, 0x80000000, 0x80000000,
		0x80000000, 0x80000000, 0, 0,
		hInstance, 0,
	)
	t.hwnd = syscall.Handle(hwnd)

	hMenu, _, _ := procCreatePopupMenu.Call()
	for _, item := range t.menuItems {
		if item.ID == 0 {
			procAppendMenuW.Call(uintptr(hMenu), MF_SEPARATOR, 0, 0)
		} else {
			text, _ := syscall.UTF16PtrFromString(item.Text)
			procAppendMenuW.Call(uintptr(hMenu), MF_STRING, uintptr(item.ID), uintptr(unsafe.Pointer(text)))
		}
	}

	tipStr := "HomeServ"
	nid := NOTIFYICONDATA{
		CbSize:           uint32(unsafe.Sizeof(NOTIFYICONDATA{})),
		HWnd:             t.hwnd,
		UID:              1,
		UFlags:           NIF_MESSAGE | NIF_TIP,
		UCallbackMessage: WM_TRAYICON,
		HIcon:            0,
	}
	tipUTF16 := utf16.Encode([]rune(tipStr))
	for i, r := range tipUTF16 {
		if i >= 127 {
			break
		}
		nid.SzTip[i] = uint16(r)
	}
	procShellNotifyIconW.Call(NIM_ADD, uintptr(unsafe.Pointer(&nid)))

	return nil
}

// RunMessageLoop runs a standard Windows message loop on the calling thread.
// Blocks until WM_QUIT is received. Use this when there's no webview to run its own loop.
func (t *Tray) RunMessageLoop() {
	var msg struct {
		HWnd    syscall.Handle
		Message uint32
		WParam  uintptr
		LParam  uintptr
		Time    uint32
		Pt      struct{ X, Y int32 }
	}
	for {
		ret, _, _ := procGetMessageW.Call(
			uintptr(unsafe.Pointer(&msg)), 0, 0, 0,
		)
		if ret == 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	t.quitOnce.Do(func() { close(t.quit) })
}

// Quit posts WM_QUIT to the thread that called Run(), causing the message loop to exit.
func (t *Tray) Quit() {
	if t.threadID != 0 {
		procPostThreadMessageW.Call(uintptr(t.threadID), WM_QUIT, 0, 0)
	}
	t.quitOnce.Do(func() { close(t.quit) })
}

// Cleanup removes the tray icon and destroys the hidden window.
// Must be called from the same thread that called Run().
func (t *Tray) Cleanup() {
	if t.hwnd != 0 {
		nid := NOTIFYICONDATA{
			CbSize: uint32(unsafe.Sizeof(NOTIFYICONDATA{})),
			HWnd:   t.hwnd,
			UID:    1,
		}
		procShellNotifyIconW.Call(NIM_DELETE, uintptr(unsafe.Pointer(&nid)))
		procDestroyWindow.Call(uintptr(t.hwnd))
		t.hwnd = 0
	}
}

func (t *Tray) QuitCh() <-chan struct{} {
	return t.quit
}
