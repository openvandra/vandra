//go:build windows

package main

import (
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// WebView2 events go-webview2 does not offer are taken here, by the COM
// interfaces' method indices in WebView2.h.

// ICoreWebView2 methods.
const (
	wvAddNavigationStarting  = 7
	wvAddPermissionRequested = 23
	wvAddNewWindowRequested  = 44
)

// Event arguments' methods.
const (
	navStartingURI          = 3 // ICoreWebView2NavigationStartingEventArgs::get_Uri
	navStartingPutCancel    = 8 // ::put_Cancel
	newWindowURI            = 3 // ICoreWebView2NewWindowRequestedEventArgs::get_Uri
	newWindowPutHandled     = 6 // ::put_Handled
	webMessageSource        = 3 // ICoreWebView2WebMessageReceivedEventArgs::get_Source
	navCompletedIsSuccess   = 3 // ICoreWebView2NavigationCompletedEventArgs::get_IsSuccess
	navCompletedErrorStatus = 4 // ::get_WebErrorStatus
	permissionURI           = 3 // ICoreWebView2PermissionRequestedEventArgs::get_Uri
	permissionKind          = 4 // ::get_PermissionKind
	permissionPutState      = 7 // ::put_State
)

const (
	permissionMicrophone = 1
	permissionCamera     = 2
	permissionAllow      = 1
	permissionDeny       = 2
)

// asPointer is the object at address p, which COM gave.
func asPointer(p uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&p)) }

// comCall calls method i of COM object obj.
func comCall(obj unsafe.Pointer, i int, args ...uintptr) uintptr {
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, i*int(unsafe.Sizeof(uintptr(0)))))
	r, _, _ := syscall.SyscallN(fn, append([]uintptr{uintptr(obj)}, args...)...)
	return r
}

// comString is the string method i of obj gives, freed after.
func comString(obj unsafe.Pointer, i int) string {
	var s *uint16
	if int32(comCall(obj, i, uintptr(unsafe.Pointer(&s)))) < 0 || s == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(s))
	return windows.UTF16PtrToString(s)
}

// handler is a COM event handler: an object whose first word is its
// method table, Invoke calling fn with the event's sender and arguments.
type handler struct {
	vtbl *[4]uintptr
	fn   func(sender, args unsafe.Pointer)
}

var (
	handlersMu sync.Mutex
	// handlers keeps every handler, which WebView2 holds by address, and
	// finds it by that address.
	handlers = map[uintptr]*handler{}

	handlerVtbl = [4]uintptr{
		syscall.NewCallback(func(this, _, out uintptr) uintptr {
			*(*uintptr)(asPointer(out)) = this
			return 0
		}),
		syscall.NewCallback(func(uintptr) uintptr { return 1 }),
		syscall.NewCallback(func(uintptr) uintptr { return 1 }),
		syscall.NewCallback(func(this, sender, args uintptr) uintptr {
			handlersMu.Lock()
			h := handlers[this]
			handlersMu.Unlock()
			if h != nil {
				h.fn(asPointer(sender), asPointer(args))
			}
			return 0
		}),
	}
)

func newHandler(fn func(sender, args unsafe.Pointer)) *handler {
	h := &handler{vtbl: &handlerVtbl, fn: fn}
	handlersMu.Lock()
	handlers[uintptr(unsafe.Pointer(h))] = h
	handlersMu.Unlock()
	return h
}

// addEvent registers fn for the event method i of webview adds.
func addEvent(webview unsafe.Pointer, i int, fn func(sender, args unsafe.Pointer)) {
	var token int64
	comCall(webview, i, uintptr(unsafe.Pointer(newHandler(fn))), uintptr(unsafe.Pointer(&token)))
}
