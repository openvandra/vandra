//go:build windows

package main

import (
	"encoding/json"
	"log/slog"
	"strings"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
)

// setupHost serves the app's own copy of the web client, for the first
// launch before any Node runs.
const setupHost = "app.vandra.example"

const setupOrigin = "https://" + setupHost

// view is the window's web view, showing the Node's UI or the first
// launch's page. Everything on it runs on the window's thread.
type view struct {
	w       *window
	chrome  *edge.Chromium
	webview *edge.ICoreWebView2
	log     *slog.Logger

	// origin is the Node's, once known; its pages stay in the window.
	origin string
	// onRequest answers what the page asks, by its origin.
	onRequest func(origin string, req request, reply func(any, error))

	reloaded time.Time
}

// request is what the page asks of the app.
type request struct {
	ID     int    `json:"id"`
	Kind   string `json:"kind"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Target string `json:"target"`
	Error  string `json:"error"`
	Name   string `json:"name"`
	Link   string `json:"link"`
}

func newView(w *window, data, web string, log *slog.Logger) *view {
	v := &view{w: w, log: log}
	c := edge.NewChromium()
	c.DataPath = data
	c.AcceleratorKeyCallback = func(key uint) bool {
		if key != 'N' || !keyPressed(0x11) || keyPressed(0x10) || keyPressed(0x12) {
			return false
		}
		// Leave the synchronous WebView2 callback before calling the page.
		w.do(func() { c.Eval("window.dispatchEvent(new Event('vandra:new-conversation'))") })
		return true
	}
	c.NavigationCompletedCallback = func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2NavigationCompletedEventArgs) {
		var ok, status int32
		comCall(unsafe.Pointer(args), navCompletedIsSuccess, uintptr(unsafe.Pointer(&ok)))
		if ok == 0 {
			comCall(unsafe.Pointer(args), navCompletedErrorStatus, uintptr(unsafe.Pointer(&status)))
			log.Warn("page did not load", "status", status)
		}
	}
	c.SetErrorCallback(func(err error) { log.Warn("web view", "err", err) })
	c.MessageCallback = func(message string, _ *edge.ICoreWebView2, args *edge.ICoreWebView2WebMessageReceivedEventArgs) {
		v.message(message, comString(unsafe.Pointer(args), webMessageSource))
	}
	c.ProcessFailedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2ProcessFailedEventArgs) {
		// The page's process can end on its own, as when it runs out of
		// memory, leaving the window blank: the page is loaded again, but
		// not over and over.
		again := time.Since(v.reloaded) > 10*time.Second
		log.Warn("web process ended", "reloading", again)
		if again {
			v.reloaded = time.Now()
			v.chrome.Eval("location.reload()")
		}
	}
	v.chrome = c
	c.Embed(uintptr(w.hwnd))
	v.webview, _ = c.GetController().GetCoreWebView2()
	if settings, err := c.GetSettings(); err == nil {
		_ = settings.PutAreDevToolsEnabled(false)
		_ = settings.PutIsStatusBarEnabled(false)
		_ = settings.PutAreHostObjectsAllowed(false)
		_ = settings.PutIsZoomControlEnabled(true)
	}
	if wv3 := c.GetICoreWebView2_3(); wv3 == nil {
		log.Warn("no virtual hosts")
	} else if err := wv3.SetVirtualHostNameToFolderMapping(setupHost, web, edge.COREWEBVIEW2_HOST_RESOURCE_ACCESS_KIND_DENY_CORS); err != nil {
		log.Warn("virtual host", "err", err, "web", web)
	}
	wv := unsafe.Pointer(v.webview)
	addEvent(wv, wvAddNavigationStarting, v.navigationStarting)
	addEvent(wv, wvAddNewWindowRequested, v.newWindowRequested)
	addEvent(wv, wvAddPermissionRequested, v.permissionRequested)
	// The page follows the monitor's scale itself. go-webview2 turns that
	// off, and its way of setting the scale passes a float where Windows
	// on x64 reads none.
	if c3 := c.GetController().GetICoreWebView2Controller3(); c3 != nil {
		_ = c3.PutShouldDetectMonitorScaleChanges(true)
	}
	v.setDark(systemDark())
	v.resize()
	_ = c.Show()
	return v
}

func (v *view) resize() { v.chrome.Resize() }

// setDark sets what shows before a page paints, as the system's theme is.
func (v *view) setDark(dark bool) {
	if dark {
		v.chrome.SetBackgroundColour(0x1f, 0x1d, 0x1a, 255)
	} else {
		v.chrome.SetBackgroundColour(255, 255, 255, 255)
	}
}

func (v *view) navigate(address string) { v.chrome.Navigate(address) }

// go sets the page's route, a conversation's, as a notice or a link asks.
func (v *view) route(route string) {
	b, _ := json.Marshal(route)
	v.chrome.Eval("location.hash = " + string(b))
}

func (v *view) isNode(address string) bool { return v.origin != "" && sameOrigin(address, v.origin) }

// navigationStarting keeps the window on the Node's pages and the app's
// own; any other address goes to the system's browser or nowhere.
func (v *view) navigationStarting(_, args unsafe.Pointer) {
	address := comString(args, navStartingURI)
	if v.isNode(address) || pageBlob(address, v.origin) || sameOrigin(address, setupOrigin) || strings.HasPrefix(address, "about:") ||
		strings.HasPrefix(address, "data:") {
		return
	}
	if external(address) {
		openExternally(address)
	}
	comCall(args, navStartingPutCancel, 1)
}

// newWindowRequested opens what a page opens in a new window in the
// system's browser instead.
func (v *view) newWindowRequested(_, args unsafe.Pointer) {
	address := comString(args, newWindowURI)
	if external(address) && (strings.HasPrefix(address, "http:") || strings.HasPrefix(address, "https:")) {
		openExternally(address)
	}
	comCall(args, newWindowPutHandled, 1)
}

// permissionRequested gives the microphone or camera only to the Node's
// own page, which asks once a person chose to give them to a page beside a
// conversation; others never.
func (v *view) permissionRequested(_, args unsafe.Pointer) {
	var kind int32
	comCall(args, permissionKind, uintptr(unsafe.Pointer(&kind)))
	if kind != permissionMicrophone && kind != permissionCamera {
		return
	}
	state := uintptr(permissionDeny)
	if v.isNode(comString(args, permissionURI)) {
		state = permissionAllow
	}
	comCall(args, permissionPutState, state)
}

// message takes the page's request, answering only the Node's page and
// the app's own.
func (v *view) message(message, source string) {
	var req request
	if len(message) > 8<<10 || json.Unmarshal([]byte(message), &req) != nil || req.ID <= 0 || req.Kind == "" {
		return
	}
	var origin string
	switch {
	case sameOrigin(source, setupOrigin):
		origin = setupOrigin
	case v.isNode(source):
		origin = v.origin
	default:
		return
	}
	id := req.ID
	v.onRequest(origin, req, func(value any, err error) {
		v.w.do(func() { v.answer(id, value, err) })
	})
}

func (v *view) answer(id int, value any, err error) {
	a := map[string]any{"reply": id}
	if err != nil {
		a["error"] = err.Error()
	} else if value != nil {
		a["value"] = value
	}
	b, _ := json.Marshal(a)
	_ = v.webview.PostWebMessageAsString(string(b))
}

func keyPressed(key uintptr) bool {
	state, _, _ := procGetKeyState.Call(key)
	return state&0x8000 != 0
}
