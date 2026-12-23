//go:build windows

package main

import (
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The app's own settings, under the user's key.
const (
	settingsKey = `Software\Vandra`
	runKey      = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValue    = "Vandra"
)

// backgroundFlag starts the app with no window, as at login.
const backgroundFlag = "--background"

// savePlacement keeps where the window is, for the next start.
func savePlacement(hwnd windows.HWND) {
	var p windowPlacement
	p.Length = uint32(unsafe.Sizeof(p))
	if r, _, _ := procGetWindowPlacement.Call(uintptr(hwnd), ptr(&p)); r == 0 {
		return
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, settingsKey, registry.SET_VALUE)
	if err != nil {
		return
	}
	defer func() { _ = k.Close() }()
	_ = k.SetBinaryValue("Window", unsafe.Slice((*byte)(unsafe.Pointer(&p)), unsafe.Sizeof(p)))
}

// restorePlacement puts the window where it was, hidden until shown.
func restorePlacement(hwnd windows.HWND) {
	k, err := registry.OpenKey(registry.CURRENT_USER, settingsKey, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer func() { _ = k.Close() }()
	b, _, err := k.GetBinaryValue("Window")
	var p windowPlacement
	if err != nil || len(b) != int(unsafe.Sizeof(p)) {
		return
	}
	copy(unsafe.Slice((*byte)(unsafe.Pointer(&p)), unsafe.Sizeof(p)), b)
	setPlacement(hwnd, p)
	// The monitors, their scale or the taskbar may have changed since, and
	// earlier versions kept places under the taskbar.
	p.Length = uint32(unsafe.Sizeof(p))
	m, ok := monitorOf(hwnd)
	if r, _, _ := procGetWindowPlacement.Call(uintptr(hwnd), ptr(&p)); r == 0 || !ok {
		return
	}
	// A placement counts from the work area's corner, not the monitor's.
	x, y := m.Work.Left-m.Monitor.Left, m.Work.Top-m.Monitor.Top
	if fitted := within(p.Normal.moved(x, y), m.Work).moved(-x, -y); fitted != p.Normal {
		p.Normal = fitted
		setPlacement(hwnd, p)
	}
}

// setPlacement puts the window at p, hidden.
func setPlacement(hwnd windows.HWND, p windowPlacement) {
	p.Length = uint32(unsafe.Sizeof(p))
	if p.ShowCmd != swShowMaximized { // that stays; any other is shown later
		p.ShowCmd = swHide
	}
	_, _, _ = procSetWindowPlacement.Call(uintptr(hwnd), ptr(&p))
	if p.ShowCmd == swShowMaximized {
		_, _, _ = procShowWindow.Call(uintptr(hwnd), swHide)
	}
}

// openAtLogin says whether Windows starts the app at login.
func openAtLogin() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()
	_, _, err = k.GetStringValue(runValue)
	return err == nil
}

// setOpenAtLogin has Windows start this app at login, in the tray, or not.
func setOpenAtLogin(on bool) error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = k.Close() }()
	if !on {
		return k.DeleteValue(runValue)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return k.SetStringValue(runValue, `"`+exe+`" `+backgroundFlag)
}

func (r rect) moved(x, y int32) rect {
	return rect{r.Left + x, r.Top + y, r.Right + x, r.Bottom + y}
}
