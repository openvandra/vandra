//go:build windows

package main

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// windowClass names the app's window, which a second launch finds to hand
// its link to.
const windowClass = "VandraWindow"

// Tray menu commands.
const (
	cmdOpen = iota + 1
	cmdLogin
	cmdQuit
)

// window is the app's one window and its tray icon. Everything on it runs
// on the thread that made it; other goroutines go through do.
type window struct {
	hwnd windows.HWND
	// onSize, onClose and the rest are the app's, called on the window's
	// thread.
	onSize    func()
	onDPI     func(dpi uint32)
	onCommand func(cmd int)
	onLink    func(link string)
	onNotice  func(target string)
	onEnd     func()
	onTheme   func(dark bool)

	mu     sync.Mutex
	queued []func()

	trayCreated uint32
	notice      string // the target of the last notice shown
}

var theWindow *window

func wndProc(hwnd windows.HWND, m uint32, wp, lp uintptr) uintptr {
	w := theWindow
	if w == nil {
		r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(m), wp, lp)
		return r
	}
	switch m {
	case wmRun:
		w.mu.Lock()
		run := w.queued
		w.queued = nil
		w.mu.Unlock()
		for _, f := range run {
			f()
		}
		return 0
	case wmSize:
		if w.onSize != nil {
			w.onSize()
		}
	case wmDPIChanged:
		suggested := (*rect)(asPointer(lp))
		_, _, _ = procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(suggested.Left), uintptr(suggested.Top),
			uintptr(suggested.Right-suggested.Left), uintptr(suggested.Bottom-suggested.Top), swpNoZOrder|swpNoActivate)
		if w.onDPI != nil {
			w.onDPI(uint32(wp & 0xffff))
		}
		return 0
	case wmClose:
		// Closing the window leaves the app in the tray, as its Node runs on.
		savePlacement(hwnd)
		w.hide()
		return 0
	case wmQueryEndSession:
		return 1
	case wmEndSession:
		if wp != 0 && w.onEnd != nil {
			w.onEnd()
		}
		return 0
	case wmSettingChange:
		if lp != 0 && windows.UTF16PtrToString((*uint16)(asPointer(lp))) == "ImmersiveColorSet" {
			dark := systemDark()
			w.setDark(dark)
			if w.onTheme != nil {
				w.onTheme(dark)
			}
		}
	case wmCopyData:
		cd := (*copyData)(asPointer(lp))
		if cd.Data == copyLink && cd.Size <= 2048*2 {
			link := windows.UTF16ToString(unsafe.Slice((*uint16)(asPointer(cd.Bytes)), cd.Size/2))
			if w.onLink != nil {
				w.onLink(link)
			}
		}
		return 1
	case wmTray:
		switch lp & 0xffff {
		case ninSelect, ninKeySelect, wmLButtonUp:
			w.show()
		case wmContextMenu:
			w.trayMenu()
		case ninBalloonUserClick:
			if w.onNotice != nil && w.notice != "" {
				w.onNotice(w.notice)
			}
		}
		return 0
	case wmCommand:
		if w.onCommand != nil {
			w.onCommand(int(wp & 0xffff))
		}
		return 0
	case wmDestroy:
		w.removeTray()
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	default:
		if w.trayCreated != 0 && m == w.trayCreated {
			// Explorer restarted: the icon is to be added again.
			w.addTray()
			return 0
		}
	}
	r, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(m), wp, lp)
	return r
}

// copyLink tags the link a second launch hands over in WM_COPYDATA.
const copyLink = 0x56414e44 // "VAND"

func newWindow() (*window, error) {
	w := &window{}
	theWindow = w
	inst, _, _ := procGetModuleHandleW.Call(0)
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	wc := wndClassEx{
		Style:     csHRedraw | csVRedraw,
		WndProc:   syscall.NewCallback(wndProc),
		Instance:  windows.Handle(inst),
		Icon:      loadIcon(systemMetric(11)), // SM_CXICON
		Cursor:    windows.Handle(cursor),
		ClassName: utf16(windowClass),
		IconSm:    loadIcon(systemMetric(smCxSmIcon)),
	}
	wc.Size = uint32(unsafe.Sizeof(wc))
	if r, _, err := procRegisterClassExW.Call(ptr(&wc)); r == 0 {
		return nil, err
	}
	hwnd, _, err := procCreateWindowExW.Call(0, ptr(utf16(windowClass)), ptr(utf16("Vandra")), wsOverlappedWin,
		cwUseDefault, cwUseDefault, firstWidth, firstHeight, 0, 0, inst, 0)
	if hwnd == 0 {
		return nil, err
	}
	w.hwnd = windows.HWND(hwnd)
	w.setDark(systemDark())
	placeFirst(w.hwnd)
	restorePlacement(w.hwnd)
	tc, _, _ := procRegisterWindowMessageW.Call(ptr(utf16("TaskbarCreated")))
	w.trayCreated = uint32(tc)
	w.addTray()
	return w, nil
}

// placeFirst sizes the window, still hidden, for the monitor Windows put it on.
func placeFirst(hwnd windows.HWND) {
	m, ok := monitorOf(hwnd)
	if !ok {
		return
	}
	dpi, _, _ := procGetDpiForWindow.Call(uintptr(hwnd))
	r := firstRect(m.Work, uint32(dpi))
	_, _, _ = procSetWindowPos.Call(uintptr(hwnd), 0, uintptr(r.Left), uintptr(r.Top),
		uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), swpNoZOrder|swpNoActivate)
}

// do runs f on the window's thread.
func (w *window) do(f func()) {
	w.mu.Lock()
	w.queued = append(w.queued, f)
	w.mu.Unlock()
	_, _, _ = procPostMessageW.Call(uintptr(w.hwnd), wmRun, 0, 0)
}

func (w *window) show() {
	if r, _, _ := procIsIconic.Call(uintptr(w.hwnd)); r != 0 {
		_, _, _ = procShowWindow.Call(uintptr(w.hwnd), swRestore)
	} else {
		_, _, _ = procShowWindow.Call(uintptr(w.hwnd), swShow)
	}
	_, _, _ = procSetForegroundWindow.Call(uintptr(w.hwnd))
}

func (w *window) hide() { _, _, _ = procShowWindow.Call(uintptr(w.hwnd), swHide) }

func (w *window) visible() bool {
	r, _, _ := procIsWindowVisible.Call(uintptr(w.hwnd))
	return r != 0
}

// setDark gives the window's title bar the system's dark or light look.
func (w *window) setDark(dark bool) {
	v := int32(0)
	if dark {
		v = 1
	}
	_, _, _ = procDwmSetWindowAttribute.Call(uintptr(w.hwnd), dwmwaDarkMode, ptr(&v), unsafe.Sizeof(v))
}

// systemDark says whether apps are to be dark, as Windows' settings say.
func systemDark() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer func() { _ = k.Close() }()
	v, _, err := k.GetIntegerValue("AppsUseLightTheme")
	return err == nil && v == 0
}

func (w *window) trayData() notifyIconData {
	d := notifyIconData{Wnd: w.hwnd, ID: 1}
	d.Size = uint32(unsafe.Sizeof(d))
	return d
}

func (w *window) addTray() {
	d := w.trayData()
	d.Flags = nifMessage | nifIcon | nifTip | nifShowTip
	d.CallbackMessage = wmTray
	d.Icon = loadIcon(systemMetric(smCxSmIcon))
	copyUTF16(d.Tip[:], "Vandra")
	_, _, _ = procShellNotifyIconW.Call(nimAdd, ptr(&d))
	d.Version = notifyIconV4
	_, _, _ = procShellNotifyIconW.Call(nimSetVersion, ptr(&d))
}

func (w *window) removeTray() {
	d := w.trayData()
	_, _, _ = procShellNotifyIconW.Call(nimDelete, ptr(&d))
}

// notify shows a notice by the system's, which opens target when clicked.
func (w *window) notify(title, body, target string) {
	w.notice = target
	d := w.trayData()
	d.Flags = nifInfo
	copyUTF16(d.InfoTitle[:], title)
	copyUTF16(d.Info[:], body)
	d.InfoFlags = niifUser | niifLargeIcon
	d.BalloonIcon = loadIcon(systemMetric(11))
	_, _, _ = procShellNotifyIconW.Call(nimModify, ptr(&d))
}

func (w *window) trayMenu() {
	menu, _, _ := procCreatePopupMenu.Call()
	defer func() { _, _, _ = procDestroyMenu.Call(menu) }()
	login := uintptr(mfString)
	if openAtLogin() {
		login |= mfChecked
	}
	_, _, _ = procAppendMenuW.Call(menu, mfString, cmdOpen, ptr(utf16("Open Vandra")))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, login, cmdLogin, ptr(utf16("Open at Login")))
	_, _, _ = procAppendMenuW.Call(menu, mfSeparator, 0, 0)
	_, _, _ = procAppendMenuW.Call(menu, mfString, cmdQuit, ptr(utf16("Quit Vandra")))
	var p point
	_, _, _ = procGetCursorPos.Call(ptr(&p))
	// The menu closes when clicked elsewhere only with the window in front.
	_, _, _ = procSetForegroundWindow.Call(uintptr(w.hwnd))
	cmd, _, _ := procTrackPopupMenu.Call(menu, tpmRightButton|tpmBottomAlign|tpmReturnCmd, uintptr(p.X), uintptr(p.Y), 0, uintptr(w.hwnd), 0)
	if cmd != 0 && w.onCommand != nil {
		w.onCommand(int(cmd))
	}
}

// run handles the window's messages until it is destroyed.
func (w *window) run() {
	var m msg
	for {
		r, _, _ := procGetMessageW.Call(ptr(&m), 0, 0, 0)
		if int32(r) <= 0 {
			return
		}
		_, _, _ = procTranslateMessage.Call(ptr(&m))
		_, _, _ = procDispatchMessageW.Call(ptr(&m))
	}
}

func (w *window) destroy() { _, _, _ = procDestroyWindow.Call(uintptr(w.hwnd)) }
