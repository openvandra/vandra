//go:build agyreal

package agy

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

func TestRealInteractiveAgy(t *testing.T) {
	home := t.TempDir()
	project := filepath.Join(home, "orchard")
	settings := filepath.Join(home, ".gemini", "antigravity-cli")
	for _, dir := range []string{project, settings} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(settings, "settings.json"), []byte(`{"modelProvider":"gemini"}`), 0600); err != nil {
		t.Fatal(err)
	}
	const first = "Check the orchard irrigation schedule."
	received := make(chan struct{}, 1)
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		generation := strings.HasSuffix(r.URL.Path, ":generateContent") || strings.HasSuffix(r.URL.Path, ":streamGenerateContent")
		if err == nil && r.Method == http.MethodPost && generation && bytes.Contains(body, []byte(first)) {
			select {
			case received <- struct{}{}:
			default:
			}
		}
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"models":[{"name":"models/gemini-2.5-flash","supportedGenerationMethods":["generateContent"]}]}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Checked.\"}]},\"finishReason\":\"STOP\"}]}\n\n")
	}))
	defer fake.Close()
	a, err := Open(t.Context(), agentplugin.Init{})
	if err != nil {
		t.Fatal(err)
	}
	env := []string{"HOME=" + home, "PATH=" + os.Getenv("PATH"), "TERM=xterm-256color", "GEMINI_API_KEY=fake", "GOOGLE_GEMINI_BASE_URL=" + fake.URL}
	terminal := a.(app.TerminalAgent)
	h, err := agentprocess.Hold(t.Context(), nil, agentprocess.Spec{
		Terminal: true, Socket: filepath.Join(t.TempDir(), "cli.sock"),
		Name: terminal.TerminalProgram(), Args: []string{terminal.TerminalPromptFlag() + "=" + first},
		Dir: project, Env: env,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer h.Forget()
	defer h.Kill()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	output := make(chan string, 1)
	go func() {
		var screen bytes.Buffer
		defer func() { output <- screen.String() }()
		buf := make([]byte, 8192)
		themeChosen, dataDeclined, trusted := false, false, false
		for screen.Len() < 1<<20 {
			n, err := h.Output().Read(buf)
			screen.Write(buf[:n])
			if !themeChosen && bytes.Contains(screen.Bytes(), []byte("Choose your color scheme")) {
				themeChosen = true
				if err := h.WriteContext(ctx, []byte("\r")); err != nil {
					return
				}
			}
			// Leave optional interaction collection unchecked and move to Done.
			if !dataDeclined && bytes.Contains(screen.Bytes(), []byte("[Done]")) {
				dataDeclined = true
				if err := h.WriteContext(ctx, []byte("\x1b[B\x1b[C\r")); err != nil {
					return
				}
			}
			if !trusted && bytes.Contains(bytes.ToLower(screen.Bytes()), []byte("trust this")) {
				trusted = true
				if err := h.WriteContext(ctx, []byte("\r")); err != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	select {
	case <-received:
	case screen := <-output:
		t.Fatalf("agy stopped before the first prompt reached the fake Gemini model: %q", screen)
	case <-ctx.Done():
		h.Release()
		t.Fatalf("the first interactive prompt did not reach the fake Gemini model: %q", <-output)
	}
}
