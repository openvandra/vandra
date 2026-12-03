package admission

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func init() {
	if len(os.Args) != 3 || os.Args[1] != "admission-test" {
		return
	}
	mode := os.Args[2]
	if mode == "password" {
		if ServePassword(os.Stdin, os.Stdout) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	configured := false
	err := Serve(os.Stdin, os.Stdout, func(method string, raw json.RawMessage) (any, error) {
		if method == "initialize" {
			id := "example"
			if mode == "identity" {
				id = "impostor"
			}
			caps := []string{"knock"}
			if strings.HasPrefix(mode, "http-") {
				caps = append(caps, "http")
			}
			schema := json.RawMessage(`{"type":"object"}`)
			if mode == "configured" {
				schema = json.RawMessage(`{"type":"object","required":["policy"],"properties":{"policy":{"type":"string","maxLength":16}}}`)
			}
			if mode == "schema" {
				schema = json.RawMessage(`{"type":"object","additionalProperties":true}`)
			}
			return Identity{ID: id, Name: "Example", Capabilities: caps, Config: schema}, nil
		}
		if mode == "configured" {
			if method == "configure" {
				var c Configuration
				if json.Unmarshal(raw, &c) != nil || c.Values["policy"] != "allow" {
					return nil, errors.New("refused policy")
				}
				configured = true
				return ConfigurationStatus{Secrets: map[string]bool{}}, nil
			}
			if method == "verify" {
				return Decision{Allow: configured}, nil
			}
		}
		if method == "http" {
			var q HTTPRequest
			if json.Unmarshal(raw, &q) != nil {
				return nil, errors.New("invalid request")
			}
			switch mode {
			case "http-timeout":
				time.Sleep(time.Minute)
			case "http-header":
				return HTTPResponse{Status: 200, Header: map[string][]string{"Authorization": {"synthetic"}}}, nil
			case "http-body":
				return HTTPResponse{Status: 200, Body: []byte(strings.Repeat("x", MaxHTTPBody+1))}, nil
			}
			return HTTPResponse{Status: 200, Body: q.Body}, nil
		}
		switch mode {
		case "slow":
			time.Sleep(200 * time.Millisecond)
		case "timeout":
			time.Sleep(time.Minute)
		case "crash":
			os.Exit(1)
		case "line":
			_, _ = os.Stdout.Write([]byte(strings.Repeat("x", maxLine+1)))
		case "malformed":
			return map[string]any{"subject": "missing decision"}, nil
		case "oversized":
			return Decision{Allow: true, Subject: strings.Repeat("x", MaxSubject+1)}, nil
		}
		return Decision{Allow: true, Subject: "synthetic-user"}, nil
	})
	if err != nil {
		os.Exit(1)
	}
	os.Exit(0)
}

func testPlugin(t *testing.T, mode string) *Plugin {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	id := "example"
	if mode == "password" {
		id = mode
	}
	p, err := Start(t.Context(), id, []string{exe, "admission-test", mode}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	return p
}

func TestPluginIdentityAndFailures(t *testing.T) {
	exe, _ := os.Executable()
	if p, err := Start(t.Context(), "example", []string{exe, "admission-test", "identity"}, t.TempDir()); err == nil {
		p.Close()
		t.Fatal("accepted a different identity")
	}
	if p, err := Start(t.Context(), "example", []string{exe, "admission-test", "schema"}, t.TempDir()); err == nil {
		p.Close()
		t.Fatal("accepted invalid schema")
	}
	for _, mode := range []string{"allow", "timeout", "crash", "malformed", "oversized", "line"} {
		t.Run(mode, func(t *testing.T) {
			p := testPlugin(t, mode)
			timeout := callTimeout
			if mode == "timeout" {
				timeout = 100 * time.Millisecond
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			got, err := p.Verify(ctx, Verification{Evidence: []byte("synthetic"), DevicePublicKey: strings.Repeat("01", 32), Origin: "https://example.test"})
			if mode == "allow" {
				if err != nil || !got.Allow || got.Subject != "synthetic-user" {
					t.Fatalf("verify: %+v %v", got, err)
				}
			} else if err == nil || got.Allow {
				t.Fatalf("failure admitted: %+v %v", got, err)
			}
		})
	}
}

func TestPasswordStorageAndVerification(t *testing.T) {
	dir := t.TempDir()
	p, err := Start(t.Context(), "password", []string{os.Args[0], "admission-test", "password"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.Close)
	if on, err := p.PasswordStatus(t.Context()); err != nil || on {
		t.Fatalf("initial: %v %v", on, err)
	}
	if on, err := p.SetPassword(t.Context(), "open sesame"); err != nil || !on {
		t.Fatalf("set: %v %v", on, err)
	}
	verify := func(password string, allow bool) {
		t.Helper()
		got, err := p.Verify(t.Context(), Verification{Evidence: []byte(password), DevicePublicKey: strings.Repeat("01", 32)})
		if err != nil || got.Allow != allow || got.Subject != "" {
			t.Fatalf("verify: %+v %v", got, err)
		}
	}
	verify("wrong guess", false)
	verify("open sesame", true)
	if _, err := p.SetPassword(t.Context(), "short"); err == nil {
		t.Fatal("short password accepted")
	}
	verify("open sesame", true)
	raw, err := os.ReadFile(filepath.Join(dir, "password.json"))
	if err != nil || bytes.Contains(raw, []byte("open sesame")) {
		t.Fatal("password not stored as a hash")
	}
	again, err := Start(t.Context(), "password", []string{os.Args[0], "admission-test", "password"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if !again.Enabled() {
		t.Fatal("startup did not cache persisted status")
	}
	restored, err := again.Verify(t.Context(), Verification{Evidence: []byte("open sesame"), DevicePublicKey: strings.Repeat("01", 32)})
	if err != nil || !restored.Allow {
		t.Fatalf("persisted password: %+v %v", restored, err)
	}
	if on, err := p.SetPassword(t.Context(), ""); err != nil || on {
		t.Fatalf("clear: %v %v", on, err)
	}
	verify("open sesame", false)
}

func waitStopped(t *testing.T, child *process) {
	t.Helper()
	deadline := time.Now().Add(time.Second * 3)
	for !child.stopped.Load() {
		if time.Now().After(deadline) {
			t.Fatal("process did not stop")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSupervisionRecoversPasswordAndRefreshesStatus(t *testing.T) {
	p := testPlugin(t, "password")
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	if _, err := p.SetPassword(t.Context(), "open sesame"); err != nil {
		t.Fatal(err)
	}
	child := p.process
	if err := child.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitStopped(t, child)
	v := Verification{Evidence: []byte("open sesame"), DevicePublicKey: strings.Repeat("01", 32)}
	if _, err := p.Verify(t.Context(), v); !errors.Is(err, errBackoff) {
		t.Fatalf("no backoff: %v", err)
	}
	if !p.Enabled() {
		t.Fatal("backoff cleared cached password status")
	}
	now = now.Add(restartDelay)
	if d, err := p.Verify(t.Context(), v); err != nil || !d.Allow {
		t.Fatalf("recovery: %+v %v", d, err)
	}
	if !p.enabled.Load() {
		t.Fatal("live password status not restored")
	}
	// Recover password management as well, and load a changed status from disk.
	child = p.process
	if err := child.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	waitStopped(t, child)
	if err := os.Remove(filepath.Join(p.dir, "password.json")); err != nil {
		t.Fatal(err)
	}
	if _, err := p.PasswordStatus(t.Context()); !errors.Is(err, errBackoff) {
		t.Fatal(err)
	}
	now = now.Add(restartDelay)
	if on, err := p.PasswordStatus(t.Context()); err != nil || on || p.enabled.Load() {
		t.Fatalf("stale password status: %v %v", on, err)
	}
	if on, err := p.SetPassword(t.Context(), "another password"); err != nil || !on {
		t.Fatalf("recovered setter: %v %v", on, err)
	}
}

func TestSupervisionBackoffAndBusy(t *testing.T) {
	p := testPlugin(t, "crash")
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	v := Verification{DevicePublicKey: strings.Repeat("01", 32)}
	for i := range 6 {
		if _, err := p.Verify(t.Context(), v); err == nil {
			t.Fatal("crashing plugin admitted")
		}
		retry := p.retry
		for range 10 {
			if _, err := p.Verify(t.Context(), v); !errors.Is(err, errBackoff) {
				t.Fatalf("restart spun: %v", err)
			}
			if p.process != nil || !p.retry.Equal(retry) {
				t.Fatal("backoff changed without time passing")
			}
		}
		delay := min(restartDelay*time.Duration(1<<i), maxRestartDelay)
		if retry.Sub(now) != delay {
			t.Fatalf("backoff %v, want %v", retry.Sub(now), delay)
		}
		now = retry
	}
	q := testPlugin(t, "slow")
	result := make(chan error, 1)
	go func() { _, err := q.Verify(t.Context(), v); result <- err }()
	deadline := time.Now().Add(3 * time.Second)
	for q.mu.TryLock() {
		q.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("verify never became busy")
		}
		time.Sleep(time.Millisecond)
	}
	if _, err := q.Verify(t.Context(), v); !errors.Is(err, ErrBusy) {
		t.Fatalf("concurrent call: %v", err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if q.process.stopped.Load() {
		t.Fatal("busy killed the plugin")
	}
	if _, err := q.Verify(t.Context(), v); err != nil {
		t.Fatalf("plugin stopped after busy: %v", err)
	}
}

func TestConfiguredProcessMustAcknowledgePolicyAgainAfterRestart(t *testing.T) {
	p := testPlugin(t, "configured")
	p.ManageConfiguration()
	now := time.Unix(1000, 0)
	p.now = func() time.Time { return now }
	v := Verification{DevicePublicKey: strings.Repeat("01", 32)}
	if d, err := p.Verify(t.Context(), v); err == nil || d.Allow {
		t.Fatal("unconfigured default policy admitted")
	}
	values := map[string]any{"policy": "allow"}
	if _, err := p.Configure(t.Context(), Configuration{Values: values}); err != nil {
		t.Fatal(err)
	}
	if p.ConfigurationActive() {
		t.Fatal("candidate admitted before Node commit")
	}
	if err := p.CommitConfiguration(map[string]any{"policy": "different"}); err == nil {
		t.Fatal("mismatched Node values admitted")
	}
	if err := p.CommitConfiguration(values); err != nil {
		t.Fatal(err)
	}
	child := p.process
	_ = child.cmd.Process.Kill()
	waitStopped(t, child)
	if p.ConfigurationActive() {
		t.Fatal("dead process still active")
	}
	if d, err := p.Verify(t.Context(), v); !errors.Is(err, errBackoff) || d.Allow {
		t.Fatal("admitted during restart backoff")
	}
	now = now.Add(restartDelay)
	if d, err := p.Verify(t.Context(), v); err != nil || !d.Allow || !p.ConfigurationActive() {
		t.Fatalf("replay failed: %+v %v", d, err)
	}
	p.InvalidateConfiguration()
	if d, err := p.Verify(t.Context(), v); err == nil || d.Allow {
		t.Fatal("invalidated policy still admitted")
	}
}
