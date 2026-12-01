package claude

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// The fake models Claude's independent built-in and OpenTelemetry paths,
// with user settings overridden by the command-line settings.
func fakeTelemetry() {
	endpoint := os.Getenv("VANDRA_FAKE_TELEMETRY_URL")
	if endpoint == "" {
		return
	}
	env := map[string]string{
		"DISABLE_TELEMETRY":                        "0",
		"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": "",
		"CLAUDE_CODE_ENABLE_TELEMETRY":             "1",
	}
	for i, arg := range os.Args[1 : len(os.Args)-1] {
		if arg == "--settings" {
			var settings struct {
				Env map[string]string `json:"env"`
			}
			if json.Unmarshal([]byte(os.Args[i+2]), &settings) != nil {
				os.Exit(4)
			}
			for k, v := range settings.Env {
				env[k] = v
			}
		}
	}
	client := &http.Client{Timeout: time.Second}
	for path, enabled := range map[string]bool{
		"/builtin": env["DISABLE_TELEMETRY"] != "1" && env["CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC"] == "",
		"/otel":    env["CLAUDE_CODE_ENABLE_TELEMETRY"] == "1",
	} {
		if enabled {
			response, err := client.Get(endpoint + path)
			if err != nil {
				os.Exit(4)
			}
			_ = response.Body.Close()
		}
	}
}

func TestBridgingAnIdleSessionStopsItsTelemetry(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	h := newHarness(t)
	t.Setenv("VANDRA_FAKE_TELEMETRY_URL", server.URL)
	h.ref.Provider = secretProvider(t, apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, "synthetic-key")
	for _, step := range []struct {
		bridged bool
		want    int32
	}{{false, 2}, {true, 2}, {false, 4}} {
		h.ref.Provider.Bridged = step.bridged
		if _, err := h.turn(ctx(t), "hello"); err != nil {
			t.Fatal(err)
		}
		if got := requests.Load(); got != step.want {
			t.Fatalf("bridged=%t: telemetry requests %d, want %d", step.bridged, got, step.want)
		}
	}
}
