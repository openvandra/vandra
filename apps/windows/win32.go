//go:build windows

package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	dwmapi   = windows.NewLazySystemDLL("dwmapi.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW              = user32.NewProc("RegisterClassExW")
	procCreateWindowExW               = user32.NewProc("CreateWindowExW")
	procDefWindowProcW                = user32.NewProc("DefWindowProcW")
	procShowWindow                    = user32.NewProc("ShowWindow")
	procGetMessageW                   = user32.NewProc("GetMessageW")
	procTranslateMessage              = user32.NewProc("TranslateMessage")
	procDispatchMessageW              = user32.NewProc("DispatchMessageW")
	procPostQuitMessage               = user32.NewProc("PostQuitMessage")
	procPostMessageW                  = user32.NewProc("PostMessageW")
	procSendMessageW                  = user32.NewProc("SendMessageW")
	procLoadImageW                    = user32.NewProc("LoadImageW")
	procLoadCursorW                   = user32.NewProc("LoadCursorW")
	procSetForegroundWindow           = user32.NewProc("SetForegroundWindow")
	procDestroyWindow                 = user32.NewProc("DestroyWindow")
	procCreatePopupMenu               = user32.NewProc("CreatePopupMenu")
	procAppendMenuW                   = user32.NewProc("AppendMenuW")
	procTrackPopupMenu                = user32.NewProc("TrackPopupMenu")
	procDestroyMenu                   = user32.NewProc("DestroyMenu")
	procGetCursorPos                  = user32.NewProc("GetCursorPos")
	procMessageBoxW                   = user32.NewProc("MessageBoxW")
	procFindWindowW                   = user32.NewProc("FindWindowW")
	procIsWindowVisible               = user32.NewProc("IsWindowVisible")
	procIsIconic                      = user32.NewProc("IsIconic")
	procGetSystemMetrics              = user32.NewProc("GetSystemMetrics")
	procRegisterWindowMessageW        = user32.NewProc("RegisterWindowMessageW")
	procSetProcessDpiAwarenessContext = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetWindowPos                  = user32.NewProc("SetWindowPos")
	procGetWindowPlacement            = user32.NewProc("GetWindowPlacement")
	procSetWindowPlacement            = user32.NewProc("SetWindowPlacement")
	procMonitorFromWindow             = user32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW               = user32.NewProc("GetMonitorInfoW")
	procGetDpiForWindow               = user32.NewProc("GetDpiForWindow")
	procShellNotifyIconW              = shell32.NewProc("Shell_NotifyIconW")
	procShellExecuteW                 = shell32.NewProc("ShellExecuteW")
	procSetAppUserModelID             = shell32.NewProc("SetCurrentProcessExplicitAppUserModelID")
	procDwmSetWindowAttribute         = dwmapi.NewProc("DwmSetWindowAttribute")
	procGetModuleHandleW              = kernel32.NewProc("GetModuleHandleW")
)

const (
	wmDestroy         = 0x0002
	wmSize            = 0x0005
	wmActivate        = 0x0006
	wmClose           = 0x0010
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmSettingChange   = 0x001A
	wmCopyData        = 0x004A
	wmCommand         = 0x0111
	wmMove            = 0x0003
	wmDPIChanged      = 0x02E0
	wmContextMenu     = 0x007B
	wmLButtonUp       = 0x0202
	wmApp             = 0x8000

	wmRun  = wmApp + 1 // runs what ui.do queued
	wmTray = wmApp + 2 // the tray icon's events

	ninSelect           = 0x0400
	ninKeySelect        = 0x0401
	ninBalloonUserClick = 0x0405

	swHide           = 0
	swShowNormal     = 1
	swShow           = 5
	swRestore        = 9
	swShowMinimized  = 2
	csHRedraw        = 0x0002
	csVRedraw        = 0x0001
	wsOverlappedWin  = 0x00CF0000
	cwUseDefault     = ^uintptr(0x7FFFFFFF) // CW_USEDEFAULT, 0x80000000
	idcArrow         = 32512
	imageIcon        = 1
	lrDefaultSize    = 0x0040
	lrShared         = 0x8000
	smCxSmIcon       = 49
	smCySmIcon       = 50
	mfString         = 0x0000
	mfSeparator      = 0x0800
	mfChecked        = 0x0008
	tpmRightButton   = 0x0002
	tpmBottomAlign   = 0x0020
	tpmReturnCmd     = 0x0100
	mbOK             = 0x0000
	mbOKCancel       = 0x0001
	mbRetryCancel    = 0x0005
	mbIconError      = 0x0010
	mbIconWarning    = 0x0030
	mbInFront        = 0x00050000 // MB_SETFOREGROUND | MB_TOPMOST
	idOK             = 1
	idRetry          = 4
	nimAdd           = 0
	nimModify        = 1
	nimDelete        = 2
	nimSetVersion    = 4
	nifMessage       = 0x01
	nifIcon          = 0x02
	nifTip           = 0x04
	nifInfo          = 0x10
	nifShowTip       = 0x80
	niifUser         = 0x04
	niifLargeIcon    = 0x20
	notifyIconV4     = 4
	swpNoZOrder      = 0x0004
	swpNoActivate    = 0x0010
	dwmwaDarkMode    = 20
	dpiPerMonitorV2  = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2, -4
	swShowNoActivate = 4
	swShowMaximized  = 3
	nearestMonitor   = 2 // MONITOR_DEFAULTTONEAREST
)

type wndClassEx struct {
	Size       uint32
	Style      uint32
	WndProc    uintptr
	ClsExtra   int32
	WndExtra   int32
	Instance   windows.Handle
	Icon       windows.Handle
	Cursor     windows.Handle
	Background windows.Handle
	MenuName   *uint16
	ClassName  *uint16
	IconSm     windows.Handle
}

type point struct{ X, Y int32 }

type msg struct {
	HWnd    windows.HWND
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
	private uint32
}

type copyData struct {
	Data  uintptr
	Size  uint32
	Bytes uintptr
}

type windowPlacement struct {
	Length  uint32
	Flags   uint32
	ShowCmd uint32
	MinPos  point
	MaxPos  point
	Normal  rect
	Device  rect
}

type monitorInfo struct {
	Size    uint32
	Monitor rect
	Work    rect // what no taskbar covers
	Flags   uint32
}

type notifyIconData struct {
	Size            uint32
	Wnd             windows.HWND
	ID              uint32
	Flags           uint32
	CallbackMessage uint32
	Icon            windows.Handle
	Tip             [128]uint16
	State           uint32
	StateMask       uint32
	Info            [256]uint16
	Version         uint32
	InfoTitle       [64]uint16
	InfoFlags       uint32
	GUIDItem        windows.GUID
	BalloonIcon     windows.Handle
}

func utf16(s string) *uint16 {
	p, _ := windows.UTF16PtrFromString(s)
	return p
}

// copyUTF16 puts s into dst, cut to fit with its terminator.
func copyUTF16(dst []uint16, s string) {
	u := windows.StringToUTF16(s)
	if len(u) > len(dst) {
		u = append(u[:len(dst)-1], 0)
	}
	copy(dst, u)
}

func ptr[T any](p *T) uintptr { return uintptr(unsafe.Pointer(p)) }

func messageBox(hwnd windows.HWND, text, title string, flags uintptr) uintptr {
	r, _, _ := procMessageBoxW.Call(uintptr(hwnd), ptr(utf16(text)), ptr(utf16(title)), flags)
	return r
}

// openExternally gives address to the program the system opens it with.
func openExternally(address string) {
	_, _, _ = procShellExecuteW.Call(0, ptr(utf16("open")), ptr(utf16(address)), 0, 0, swShowNormal)
}

// loadIcon is the app's icon, at size, from its resources.
func loadIcon(size int) windows.Handle {
	inst, _, _ := procGetModuleHandleW.Call(0)
	h, _, _ := procLoadImageW.Call(inst, ptr(utf16("APP")), imageIcon, uintptr(size), uintptr(size), 0)
	return windows.Handle(h)
}

// monitorOf is the monitor hwnd is on, or the nearest one.
func monitorOf(hwnd windows.HWND) (monitorInfo, bool) {
	var m monitorInfo
	m.Size = uint32(unsafe.Sizeof(m))
	h, _, _ := procMonitorFromWindow.Call(uintptr(hwnd), nearestMonitor)
	r, _, _ := procGetMonitorInfoW.Call(h, ptr(&m))
	return m, r != 0
}

func systemMetric(i int) int {
	r, _, _ := procGetSystemMetrics.Call(uintptr(i))
	return int(r)
}
