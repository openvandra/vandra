//go:build windows

// Command Vandra is the Windows app: a window on the Node it runs.
package main

import (
	"errors"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The window and the web view live on the thread that made them.
func init() { runtime.LockOSThread() }

// instance names the mutex one running app holds.
const instance = `Local\Vandra.App`

func claimInstance(name string) (windows.Handle, error) {
	m, err := windows.CreateMutex(nil, true, utf16(name))
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		// SendMessage can wait for the old window through a relaunch.
		// Our handle alone would keep the old mutex alive until then.
		_ = windows.CloseHandle(m)
		return 0, err
	}
	return m, err
}

func main() {
	link, background := "", false
	for _, a := range os.Args[1:] {
		switch {
		case a == quitFlag:
			quitRunning()
			return
		case a == backgroundFlag:
			background = true
		case strings.HasPrefix(strings.ToLower(a), "vandra:"):
			link = a
		}
	}
	mutex, err := claimInstance(instance)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		handOver(link)
		return
	}
	if err != nil {
		messageBox(0, "Vandra could not check for another instance: "+err.Error(), "Vandra", mbOK|mbIconError)
		os.Exit(1)
	}
	_, _, _ = procSetProcessDpiAwarenessContext.Call(dpiPerMonitorV2)
	_, _, _ = procSetAppUserModelID.Call(ptr(utf16("Vandra.App")))
	if !haveWebView() {
		os.Exit(1)
	}
	a, err := newApp()
	if err != nil {
		messageBox(0, "Vandra could not start: "+err.Error(), "Vandra", mbOK|mbIconError)
		os.Exit(1)
	}
	a.mutex = mutex
	a.run(link, background)
}

// quitFlag asks the running app to quit, as its menu's Quit does, and
// waits until it has, as the uninstaller does before removing it.
const quitFlag = "--quit"

func quitRunning() {
	hwnd, _, _ := procFindWindowW.Call(ptr(utf16(windowClass)), 0)
	if hwnd == 0 {
		return
	}
	_, _, _ = procPostMessageW.Call(hwnd, wmCommand, cmdQuit, 0)
	m, err := windows.OpenMutex(windows.SYNCHRONIZE, false, utf16(instance))
	if err != nil {
		return
	}
	defer func() { _ = windows.CloseHandle(m) }()
	// The mutex is let go, or abandoned, as the app ends.
	if ev, _ := windows.WaitForSingleObject(m, 20_000); ev == windows.WAIT_OBJECT_0 || ev == windows.WAIT_ABANDONED {
		_ = windows.ReleaseMutex(m)
	}
}

// handOver gives the running app this launch's link, or asks it to show.
func handOver(link string) {
	hwnd, _, _ := procFindWindowW.Call(ptr(utf16(windowClass)), 0)
	if hwnd == 0 {
		return
	}
	text := windows.StringToUTF16(link)
	cd := copyData{Data: copyLink, Size: uint32(2 * (len(text) - 1))}
	if len(text) > 1 {
		cd.Bytes = uintptr(unsafe.Pointer(&text[0]))
	}
	_, _, _ = procSendMessageW.Call(hwnd, wmCopyData, 0, ptr(&cd))
	runtime.KeepAlive(text)
}

// app is the window, its web view, the Node and the first launch's setup.
type app struct {
	w        *window
	v        *view
	node     *node
	setup    *setup
	log      *slog.Logger
	mutex    windows.Handle
	logs     string
	exe      string
	quitting bool

	key      *appKey // the Node's, once it serves
	readyKey *appKey // the Node's, while the first launch's page still shows
	nodeWait func(any, error)
	pending  string // a route a link asked for before the Node's page was there
	updates  *updates
}

func newApp() (*app, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	home := filepath.Dir(exe)
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	local := os.Getenv("LOCALAPPDATA")
	if !filepath.IsAbs(local) {
		return nil, errors.New("no local application data folder")
	}
	env := func(key, fallback string) string {
		if v := os.Getenv(key); v != "" {
			return v
		}
		return fallback
	}
	// The same directory vandra node uses by default. The overrides keep a
	// trial run away from the real Node's state and agents.
	logs := env("VANDRA_LOGS", filepath.Join(local, "Vandra", "Logs"))
	if err := os.MkdirAll(logs, 0o700); err != nil {
		return nil, err
	}
	a := &app{logs: logs, exe: exe}
	a.log = pageLog(logs)
	a.node = &node{
		log:     a.log,
		binary:  filepath.Join(home, "bin", "vandra.exe"),
		dir:     env("VANDRA_DIR", filepath.Join(config, "vandra")),
		scratch: os.Getenv("VANDRA_SCRATCH"),
		logs:    logs,
		listen:  env("VANDRA_LISTEN", "127.0.0.1:7878"),
		agents:  env("VANDRA_AGENTS", "auto"),
	}
	if a.w, err = newWindow(); err != nil {
		return nil, err
	}
	a.v = newView(a.w, env("VANDRA_WEBVIEW", filepath.Join(local, "Vandra", "WebView")), filepath.Join(home, "web"), logs, a.log)
	return a, nil
}

func (a *app) run(link string, background bool) {
	a.w.onSize = a.v.resize
	a.w.onDPI = func(uint32) { a.v.resize() }
	a.w.onTheme = a.v.setDark
	a.w.onCommand = a.command
	a.w.onLink = func(l string) { a.openLink(l) }
	a.w.onNotice = func(target string) {
		if isRoute(target) {
			a.v.route(target)
			a.w.show()
		}
	}
	a.w.onEnd = func() {
		a.v.failure.ending.Store(true)
		a.node.detach()
	}
	a.v.onRequest = a.request
	a.node.onLink = func(k appKey) { a.w.do(func() { a.linked(k) }) }
	a.node.onFailure = func(why string) { a.w.do(func() { a.failed(why) }) }
	if setupNeeded(a.node.dir) {
		a.setup = &setup{binary: a.node.binary, dir: a.node.dir}
		a.setup.onReady = func(network string) { a.node.start(network) }
		// The folder a host maps serves files only, not a folder's index.
		a.v.navigate(setupOrigin + "/index.html")
		background = false
	} else {
		a.node.start("")
	}
	if link != "" {
		a.openLink(link)
	} else if !background {
		a.w.show()
	}
	a.updates = watchUpdates(a.exe, func(next os.FileInfo) { a.w.do(func() { a.relaunch(next) }) })
	a.w.run()
}

// linked opens the Node's UI, or waits for the first launch's page to.
func (a *app) linked(k appKey) {
	a.key = &k
	if a.setup != nil {
		a.readyKey = &k
		if a.nodeWait != nil {
			a.nodeWait(nil, nil)
			a.nodeWait = nil
		}
		return
	}
	a.openNode(k)
}

func (a *app) openNode(k appKey) {
	a.setup = nil
	a.v.origin = k.origin()
	a.v.navigate(k.URL)
	if a.pending != "" {
		route := a.pending
		a.pending = ""
		a.v.route(route)
	}
}

// openLink hands a vandra:// link to the page as it is: the first
// launch's, or the Node's once it is loaded. It does nothing until the
// person confirms there.
func (a *app) openLink(link string) {
	a.w.show()
	route := openRoute(link)
	switch {
	case route == "":
	case a.setup != nil:
		a.v.navigate(setupOrigin + "/index.html" + route)
	case a.v.origin == "":
		a.pending = route
	default:
		a.v.route(route)
	}
}

// rejoin has this machine join the Network link invites to, as the person
// chose on the page: the Node stops, agents carry on with their turns, and
// the first launch's page joins, dropping the Network it was in.
func (a *app) rejoin(link string) {
	if !a.stopForRestart() {
		return
	}
	a.key, a.readyKey, a.v.origin = nil, nil, ""
	a.setup = &setup{binary: a.node.binary, dir: a.node.dir, force: true}
	a.setup.onReady = func(network string) { a.node.start(network) }
	a.v.navigate(setupOrigin + "/index.html" + joinRoute(link))
}

func (a *app) command(cmd int) {
	switch cmd {
	case cmdOpen:
		a.w.show()
	case cmdLogin:
		if err := setOpenAtLogin(!openAtLogin()); err != nil {
			messageBox(a.w.hwnd, err.Error(), "Vandra", mbOK|mbIconError)
		}
	case cmdQuit:
		a.quit()
	}
}

func (a *app) quit() {
	if a.quitting {
		return
	}
	a.quitting = true
	a.v.failure.ending.Store(true)
	if a.setup != nil {
		a.setup.cancel()
	}
	a.w.hide()
	// The agents' turns go on, for the Node of the app opened next.
	a.node.detach()
	a.w.destroy()
}

func (a *app) stopForRestart() bool {
	if a.node.detach() {
		return true
	}
	a.log.Warn("Node handoff timed out")
	if !a.confirmRestart(instance, func() {
		messageBox(a.w.hwnd, "The Node is still shutting down. Vandra will check again when you click OK.", "Vandra", mbOK|mbIconError)
	}) || !a.node.detach() {
		a.quit()
		return false
	}
	return true
}

// The dialog pumps messages and can outlive the app's ownership of the installation.
func (a *app) confirmRestart(name string, show func()) bool {
	a.releaseInstance()
	show()
	if a.quitting {
		return false
	}
	m, err := claimInstance(name)
	if err != nil {
		a.log.Warn("lost instance during shutdown", "error", err)
		return false
	}
	a.mutex = m
	return true
}

func (a *app) releaseInstance() {
	_ = windows.ReleaseMutex(a.mutex)
	_ = windows.CloseHandle(a.mutex)
	a.mutex = 0
}

// relaunch starts the version installed in place of this one, leaving the
// agents' turns running for its Node to follow.
func (a *app) relaunch(next os.FileInfo) {
	if a.quitting {
		return
	}
	a.v.failure.ending.Store(true)
	shown := a.w.visible()
	if !a.stopForRestart() {
		return
	}
	// Setup may have replaced the files while a dialog was open.
	err := a.updates.validate(a.exe, next)
	a.releaseInstance()
	if err != nil {
		a.log.Error("refused automatic restart", "error", err)
		messageBox(a.w.hwnd, "Vandra cannot restart automatically: "+err.Error()+". Install a newer release and reopen Vandra.", "Vandra", mbOK|mbIconError)
		a.quit()
		return
	}
	a.quitting = true
	args := []string{}
	if !shown {
		args = append(args, backgroundFlag)
	}
	if err := startDetached(a.exe, args...); err != nil {
		a.log.Warn("relaunch", "err", err)
	}
	a.w.destroy()
}

func (a *app) failed(why string) {
	if a.setup != nil && a.nodeWait != nil {
		a.nodeWait(nil, errors.New(why))
		a.nodeWait = nil
	}
	text := "Vandra could not start its Node.\n\n" + why + "\n\nThe log is in " + a.logs + "."
	if messageBox(a.w.hwnd, text, "Vandra", mbRetryCancel|mbIconError) == idRetry {
		a.node.start("")
		return
	}
	a.quit()
}

// request answers the page: the Node's, for what only the system can do;
// the app's own first-launch page, for the first launch's choice.
func (a *app) request(origin string, r request, reply func(any, error)) {
	if origin == setupOrigin {
		a.answerSetup(r, reply)
		return
	}
	switch r.Kind {
	case "deviceKey":
		if a.key == nil {
			reply(nil, nil)
			return
		}
		reply(a.key.device(), nil)
	case "notify":
		if !isRoute(r.Target) {
			reply(nil, errors.New("malformed notice"))
			return
		}
		a.w.notify(cut(r.Title, 63), cut(r.Body, 255), r.Target)
		reply(nil, nil)
	case "pageError":
		a.log.Error("page", "error", cut(r.Error, 4000))
		reply(nil, nil)
	case "rejoin":
		if r.Link == "" || len(r.Link) > 4096 {
			reply(nil, errors.New("malformed link"))
			return
		}
		reply(nil, nil)
		link := r.Link
		a.w.do(func() { a.rejoin(link) })
	default:
		reply(nil, errors.New("unknown request"))
	}
}

func (a *app) answerSetup(r request, reply func(any, error)) {
	s := a.setup
	if s == nil {
		reply(nil, errors.New("not allowed"))
		return
	}
	switch r.Kind {
	case "setupName":
		reply(fullName(), nil)
	case "setupDiscover":
		s.discover(reply)
	case "setupStart":
		if !validName(r.Name) {
			reply(nil, errors.New("invalid name"))
			return
		}
		s.start(r.Name)
		reply(nil, nil)
	case "setupJoin":
		if len(r.Link) > 4096 {
			reply(nil, errors.New("malformed link"))
			return
		}
		s.join(r.Link, func(code string, err error) { reply(code, err) })
	case "setupWait":
		s.wait(func(err error) { reply(nil, err) })
	case "setupNode":
		if a.readyKey != nil {
			reply(nil, nil)
		} else {
			a.nodeWait = reply
		}
	case "setupOpen":
		reply(nil, nil)
		if k := a.readyKey; k != nil {
			a.readyKey = nil
			a.openNode(*k)
		}
	case "setupLocalNetwork":
		reply(nil, nil)
	case "setupCancel":
		s.cancel()
		reply(nil, nil)
	default:
		reply(nil, errors.New("unknown request"))
	}
}

// fullName is the person's name, as Windows knows it, for a new Network.
func fullName() string {
	u, err := user.Current()
	if err != nil {
		return ""
	}
	name := u.Name
	if name == "" {
		name = u.Username
	}
	// Without a full name it is the account's, after its machine's.
	if _, after, ok := strings.Cut(name, `\`); ok {
		name = after
	}
	return name
}

// cut is s in at most n characters.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
