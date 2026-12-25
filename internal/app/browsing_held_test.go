package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app/browser"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// pipeEnv has this test binary run as the browser's pipe, the browser
// following "--" in its arguments.
const pipeEnv = "VANDRA_TEST_BROWSER_PIPE"

func TestMain(m *testing.M) {
	if os.Getenv(pipeEnv) == "1" {
		if i := slices.Index(os.Args, "--"); i >= 0 {
			if err := RunBrowserPipe(os.Args[i+1:], os.Stdin, os.Stdout); err != nil {
				os.Exit(1)
			}
			os.Exit(0)
		}
	}
	os.Exit(m.Run())
}

// A page an agent opened carries on while the Node restarts, under its
// id and its session, logged in as it was; a Node stopping for good
// closes it.
func TestAPageOutlivesTheNodeRestarting(t *testing.T) {
	// Short, as a socket's path is bounded.
	dir, err := os.MkdirTemp("", "vb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	t.Setenv(pipeEnv, "1")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `<title>Form</title><input id=n aria-label=Name>`)
	}))
	defer site.Close()
	held := func(a *App) {
		a.Browser = dir
		a.BrowserPipe = []string{os.Args[0], "--"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call := func(f *fixture, name string, args any) (string, error) {
		raw, _ := json.Marshal(args)
		return f.app.toolFuncs[name](ctx, "s1", nil, raw)
	}
	before := newFixtureWith(t, func(g *gate) Agent { return g }, held)
	opened, err := call(before, "browser_open", map[string]string{"url": site.URL})
	if err != nil {
		t.Fatal(err)
	}
	page := strings.TrimSuffix(strings.Fields(opened)[1], ":")
	if _, err := call(before, "browser_act", map[string]any{"page": page, "type": map[string]any{"target": map[string]any{"ref": "e" + elementOf(t, opened, `textbox "Name"`)}, "text": "Ada"}}); err != nil {
		t.Fatal(err)
	}
	before.stopWith(ErrDetached)

	after := newFixtureWith(t, func(g *gate) Agent { return g }, held)
	typed, err := call(after, "browser_evaluate", map[string]any{"page": page, "expression": "n.value"})
	if err != nil || typed != `"Ada"` {
		t.Fatalf("after the restart: %q, %v", typed, err)
	}
	var row apppb.BrowserTab
	_ = proto.Unmarshal(after.rows(browserTabsName)[page], &row)
	if row.GetSession() != "s1" {
		t.Fatalf("listed as %v", &row)
	}
	after.stop()
	// Its holder goes once the browser has.
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		sockets, _ := filepath.Glob(filepath.Join(dir, heldSocket))
		if len(sockets) == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("still held: %v", sockets)
		}
	}
}

// A browser a Node before started with other switches, as an older Node
// did, is closed rather than taken back: it could not stream its pages.
func TestABrowserStartedOtherwiseIsClosed(t *testing.T) {
	dir, err := os.MkdirTemp("", "vb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if from := os.Getenv("VANDRA_TEST_BROWSER_DIR"); from != "" {
		if err := os.Symlink(filepath.Join(from, "chrome"), filepath.Join(dir, "chrome")); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := browser.Find(dir); !ok {
		t.Skip("no Chromium-based browser on this machine")
	}
	startsBrowsers(t)
	t.Setenv(pipeEnv, "1")
	held := func(a *App) {
		a.Browser = dir
		a.BrowserPipe = []string{os.Args[0], "--"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	call := func(f *fixture, name string, args any) (string, error) {
		raw, _ := json.Marshal(args)
		return f.app.toolFuncs[name](ctx, "s1", nil, raw)
	}
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {}))
	defer site.Close()
	before := newFixtureWith(t, func(g *gate) Agent { return g }, held)
	opened, err := call(before, "browser_open", map[string]string{"url": site.URL})
	if err != nil {
		t.Fatal(err)
	}
	page := strings.TrimSuffix(strings.Fields(opened)[1], ":")
	before.stopWith(ErrDetached)
	sockets, _ := filepath.Glob(filepath.Join(dir, heldSocket))
	if len(sockets) != 1 {
		t.Fatalf("held on %v", sockets)
	}
	h, err := agentprocess.Attach(ctx, sockets[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := h.SetTag([]byte(`{"switches":"older"}`)); err != nil {
		t.Fatal(err)
	}
	h.Release()

	after := newFixtureWith(t, func(g *gate) Agent { return g }, held)
	if _, err := call(after, "browser_evaluate", map[string]any{"page": page, "expression": "1"}); err == nil {
		t.Fatal("a page of a browser started otherwise is taken back")
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(sockets[0]); os.IsNotExist(err) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("a browser started otherwise runs on")
		}
	}
	after.stop()
}

// elementOf is the number of the element of outline described as what.
func elementOf(t *testing.T, outline, what string) string {
	t.Helper()
	for _, l := range strings.Split(outline, "\n") {
		if strings.Contains(l, what) {
			return strings.Trim(strings.Fields(strings.TrimSpace(l))[0], "[]e")
		}
	}
	t.Fatalf("no %q in\n%s", what, outline)
	return ""
}
