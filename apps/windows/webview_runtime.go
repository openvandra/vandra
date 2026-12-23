//go:build windows

package main

import (
	"log/slog"
	"os"
	"sync"
	"sync/atomic"

	"github.com/wailsapp/go-webview2/webviewloader"
)

// webviewPage is Microsoft's own page for people installing the WebView2
// Runtime.
const webviewPage = "https://developer.microsoft.com/microsoft-edge/webview2/consumer/"

const webviewMissingText = "Vandra needs the Microsoft Edge WebView2 Runtime to show its window, and this PC does not have it.\n\n" +
	"Choose OK to open Microsoft's download page. Install the runtime from there, then open Vandra again.\n\n" + webviewPage

// haveWebView says whether the WebView2 Runtime is installed, as the web view
// will look for it. When it is not, the person is told and may open
// Microsoft's page to get it.
func haveWebView() bool {
	if !webviewMissing(webviewloader.GetAvailableCoreWebView2BrowserVersionString("")) {
		return true
	}
	if messageBox(0, webviewMissingText, "Vandra", mbOKCancel|mbIconWarning|mbInFront) == idOK {
		openExternally(webviewPage)
	}
	return false
}

func webviewFailedText(err error, logs string) string {
	return "Vandra has to close: the web view that shows its window failed.\n\n" + cut(err.Error(), 500) +
		"\n\nOpen Vandra again. If this keeps happening, repair or reinstall the Microsoft Edge WebView2 Runtime:\n" +
		webviewPage + "\n\nThe log is in " + logs + "."
}

// webviewFailure ends the app on an error of the web view, saying why. The
// library ends the process after most errors but, when no environment could
// be made, waits forever with no window.
type webviewFailure struct {
	log    *slog.Logger
	logs   string
	ending atomic.Bool // the app is quitting: nobody is to be told
	once   sync.Mutex  // held for good by the first failure, the only one shown
}

func (f *webviewFailure) handle(err error) {
	f.log.Error("web view", "err", err)
	if f.ending.Load() {
		return
	}
	f.once.Lock()
	// The box runs on another thread, so that this one, often the window's,
	// handles no messages meanwhile and cannot fail again under it.
	shown := make(chan struct{})
	go func() {
		messageBox(0, webviewFailedText(err, f.logs), "Vandra", mbOK|mbIconError|mbInFront)
		close(shown)
	}()
	<-shown
	os.Exit(1)
}
