package node

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node/selfupdate"
)

func TestUpdateAutoCheckSurvivesRestart(t *testing.T) {
	dir := t.TempDir()
	var published []app.UpdateInfo
	start := func() *updateManager {
		return newUpdateManager(t.Context(), dir, 0, UpdateConfig{Version: "1.0.0"}, slog.New(slog.DiscardHandler), func(info app.UpdateInfo) {
			published = append(published, info)
		})
	}
	m := start()
	if !m.info.AutoCheck {
		t.Fatal("a new Node does not check for releases")
	}
	if _, err := m.SetUpdateAutoCheck(false); err != nil {
		t.Fatal(err)
	}
	if len(published) != 1 || published[0].AutoCheck {
		t.Fatalf("published %+v", published)
	}
	if start().info.AutoCheck {
		t.Fatal("turning checks off did not last")
	}
}

// An install takes the release published when it starts: the one the last
// check found may since have been replaced, or withdrawn.
func TestUpdateInstallTakesThePublishedRelease(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	archives := map[string][]byte{"/a": tarred(t, "a"), "/b": tarred(t, "b"), "/c": tarred(t, "c")}
	var envelope atomic.Pointer[[]byte]
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/stable.json" {
			_, _ = w.Write(*envelope.Load())
			return
		}
		_, _ = w.Write(archives[r.URL.Path])
	}))
	t.Cleanup(srv.Close)
	publish := func(built int64, version, path string, required ...bool) {
		sum := sha256.Sum256(archives[path])
		m, _ := json.Marshal(map[string]any{"version": version, "built": built, "required": len(required) > 0 && required[0], "files": map[string]any{
			"linux-amd64": map[string]any{"url": srv.URL + path, "sha256": hex.EncodeToString(sum[:]), "size": len(archives[path])},
		}})
		b, _ := json.Marshal(map[string]string{
			"manifest":  base64.StdEncoding.EncodeToString(m),
			"signature": base64.StdEncoding.EncodeToString(ed25519.Sign(key, m)),
		})
		envelope.Store(&b)
	}
	start := func() (*updateManager, string) {
		exe := filepath.Join(t.TempDir(), "vandra")
		if err := os.WriteFile(exe, []byte("old"), 0o700); err != nil {
			t.Fatal(err)
		}
		m := newUpdateManager(t.Context(), t.TempDir(), 100, UpdateConfig{Version: "1.0.0", Manifest: srv.URL + "/stable.json"},
			slog.New(slog.DiscardHandler), func(app.UpdateInfo) {})
		m.updater.Key, m.updater.Client, m.updater.Exe, m.updater.Platform = pub, srv.Client(), exe, "linux-amd64"
		m.info.Unsupported = ""
		m.try = func(context.Context, string, selfupdate.Release) error { return nil }
		return m, exe
	}
	settled := func(m *updateManager) app.UpdateInfo {
		m.wg.Wait()
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.info
	}
	installed := func(exe string) string {
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	for _, force := range []bool{false, true} {
		name := "concurrent owner installs"
		if force {
			name = "forced device install during owner install"
		}
		t.Run(name, func(t *testing.T) {
			publish(200, "2.0.0", "/a")
			m, exe := start()
			_, _, plan, err := m.InspectUpdate(t.Context(), true)
			if err != nil || plan == nil {
				t.Fatalf("inspect: %v, %v", plan, err)
			}
			raceOwnerInstall(t, m, plan, force)
			if info := settled(m); info.State != app.UpdateError || installed(exe) != "old" {
				t.Fatalf("competing install bypassed the active turn: %+v", info)
			}
		})
	}
	for _, mode := range []string{"success", "changed", "drain timeout", "late turn", "no pause hook"} {
		t.Run("owner "+mode, func(t *testing.T) {
			publish(200, "2.0.0", "/a", true)
			m, exe := start()
			dir := shortDir(t)
			id, err := loadIdentity(dir)
			if err != nil {
				t.Fatal(err)
			}
			nodes, stopNodes, err := newAppNodes(id, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer stopNodes()
			a := &app.App{Nodes: nodes, Updates: m}
			ln, err := listenControl(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = ln.Close() }()
			owners := &nodeOwners{application: a, roster: id.Roster, signer: id.Signer}
			go serveControl(t.Context(), ln, nil, nil, nil, nil, owners, m.log, nil, nil, nil)
			paused := false
			m.pauseTurns = func(bool) (func(), error) {
				if mode == "late turn" {
					return nil, errors.New("agent started")
				}
				paused = true
				return func() { paused = false }, nil
			}
			if mode == "no pause hook" {
				m.pauseTurns = nil
			}
			m.drain = func(context.Context) (func(), error) {
				if mode == "changed" {
					publish(300, "3.0.0", "/b")
				}
				if mode == "drain timeout" {
					return func() {}, context.DeadlineExceeded
				}
				return func() {}, nil
			}
			answer, err := Ask(dir, "update nodes")
			var list []UpdateNode
			if err != nil || json.Unmarshal([]byte(answer), &list) != nil || len(list) != 1 || !list[0].Local {
				t.Fatalf("owners: %s %v", answer, err)
			}
			request := func(check bool, plan *apppb.PlannedUpdate) *apppb.UpdateInspection {
				b, _ := json.Marshal(UpdateRequest{Key: list[0].Key, Check: check, Install: plan})
				s, err := Ask(dir, "update "+string(b))
				var v apppb.UpdateInspection
				if err != nil || json.Unmarshal([]byte(s), &v) != nil {
					t.Fatalf("status: %s %v", s, err)
				}
				return &v
			}
			plan := request(true, nil)
			if plan.GetTarget().GetVersion() != "2.0.0" || plan.Platform != "linux-amd64" || settled(m).State != app.UpdateIdle || installed(exe) != "old" {
				t.Fatalf("inspection started required install or wrong plan: %v", plan)
			}
			request(false, plan.Target)
			info := settled(m)
			status := request(false, nil)
			if paused {
				t.Fatal("admission not restored")
			}
			if mode == "success" {
				if status.Current.State != apppb.UpdateState_UPDATE_STATE_READY || installed(exe) != "a" {
					t.Fatalf("install: %v", status)
				}
			} else if info.State != app.UpdateError || installed(exe) != "old" {
				t.Fatalf("unsafe replacement: %v", status)
			}
		})
	}
	publish(200, "2.0.0", "/a")
	m, exe := start()
	m.CheckUpdate()
	if info := settled(m); info.Available != "2.0.0" {
		t.Fatalf("check found %q", info.Available)
	}
	publish(300, "3.0.0", "/b")
	if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if info := settled(m); info.State != app.UpdateReady || info.Available != "3.0.0" || installed(exe) != "b" {
		t.Fatalf("installed %q as %+v", installed(exe), info)
	}

	m, exe = start()
	m.CheckUpdate()
	settled(m)
	publish(50, "0.5.0", "/a")
	if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if info := settled(m); info.State != app.UpdateIdle || info.Error != "" || info.Available != "" || installed(exe) != "old" {
		t.Fatalf("installed %q as %+v", installed(exe), info)
	}

	// One that never saw a release looks for it as it installs.
	publish(400, "4.0.0", "/c")
	m, exe = start()
	if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
		t.Fatal(err)
	}
	if info := settled(m); info.State != app.UpdateReady || info.Available != "4.0.0" || installed(exe) != "c" {
		t.Fatalf("installed %q as %+v", installed(exe), info)
	}

	t.Run("required withdrawn before install", func(t *testing.T) {
		publish(200, "2.0.0", "/a", true)
		m, exe := start()
		m.audit = func(string) error { publish(300, "3.0.0", "/b"); return nil }
		m.CheckUpdate()
		if info := settled(m); info.State != app.UpdateError || installed(exe) != "old" {
			t.Fatalf("installed a release no longer required: file=%q, info=%+v", installed(exe), info)
		}
	})
	t.Run("startup check installs and restarts", func(t *testing.T) {
		publish(200, "2.0.0", "/a", true)
		m, exe := start()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		m.ctx, m.first, m.every = ctx, time.Millisecond, time.Millisecond
		m.restart = cancel
		done := make(chan struct{})
		go func() { m.run(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("required startup update never restarted")
		}
		if info := settled(m); info.State != app.UpdateReady || installed(exe) != "a" {
			t.Fatalf("startup required update: file=%q, info=%+v", installed(exe), info)
		}
	})

	t.Run("waits for agent installs", func(t *testing.T) {
		publish(200, "2.0.0", "/a", true)
		m, exe := start()
		m.info.AutoCheck = true
		var restarts int
		m.restart = func() { restarts++ }
		installing := true
		m.reserve = func(context.Context) (func(), error) {
			if installing {
				return nil, app.ErrAgentsInstalling
			}
			return func() {}, nil
		}
		// Asked for or required, the release takes the same reservation.
		if _, err := m.InstallUpdate(t.Context(), ""); !errors.Is(err, app.ErrAgentsInstalling) {
			t.Fatalf("an update asked while an agent installs: %v", err)
		}
		m.CheckUpdate()
		if info := settled(m); installed(exe) != "old" || restarts != 0 || info.Available != "2.0.0" {
			t.Fatalf("installed while an agent installs: file=%q, info=%+v, restarts=%d", installed(exe), info, restarts)
		}
		// The next check, with none under way, installs it.
		installing = false
		m.CheckUpdate()
		if info := settled(m); installed(exe) != "a" || info.State != app.UpdateReady || restarts != 1 {
			t.Fatalf("not installed once agents ended: file=%q, info=%+v, restarts=%d", installed(exe), info, restarts)
		}
	})

	digest := func(path string) string {
		sum := sha256.Sum256(archives[path])
		return hex.EncodeToString(sum[:])
	}
	t.Run("a build that failed its trial is refused until retried", func(t *testing.T) {
		publish(200, "2.0.0", "/a", true)
		m, exe := start()
		tried := 0
		fail := func(context.Context, string, selfupdate.Release) error {
			tried++
			return &trialError{version: "2.0.0", reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED}
		}
		m.try = fail
		for range 2 {
			m.CheckUpdate()
			settled(m)
		}
		info := settled(m)
		if f := info.LastFailure; tried != 1 || !info.AvailableRefused || !f.GetRefused() || !f.GetRequired() || f.GetRetryMs() != 0 || installed(exe) != "old" {
			t.Fatalf("after %d trials: %+v", tried, info)
		}

		// Restarted, the Node still refuses it, to a check and a person alike.
		dir := m.dir
		m, exe = start()
		var err error
		if m.state, err = loadUpdateState(dir, 100); err != nil {
			t.Fatal(err)
		}
		m.dir, m.try = dir, fail
		m.CheckUpdate()
		settled(m)
		if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		if info := settled(m); tried != 1 || info.State != app.UpdateError {
			t.Fatalf("after %d trials: %+v", tried, info)
		}
		_, _, plan, err := m.InspectUpdate(t.Context(), true)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := m.ApplyUpdate(t.Context(), plan); !errors.Is(err, app.ErrUpdateRefused) {
			t.Fatalf("a refused release applied: %v", err)
		}

		// Consent to retry one covers no other published since.
		m.state.Refused = append(m.state.Refused, refusedRelease{SHA256: digest("/b"), Version: "3.0.0", Built: 300})
		publish(300, "3.0.0", "/b")
		if _, err := m.InstallUpdate(t.Context(), digest("/a")); err != nil {
			t.Fatal(err)
		}
		if settled(m); tried != 1 {
			t.Fatal("tried a refused release nobody asked for")
		}
		m.CheckUpdate()
		settled(m)
		if _, err := m.InstallUpdate(t.Context(), digest("/a")); !errors.Is(err, errTargetChanged) || tried != 1 {
			t.Fatalf("stale confirmation: %v after %d trials", err, tried)
		}

		publish(200, "2.0.0", "/a", true)
		m.CheckUpdate()
		settled(m)
		m.try = func(context.Context, string, selfupdate.Release) error { return nil }
		if _, err := m.InstallUpdate(t.Context(), digest("/a")); err != nil {
			t.Fatal(err)
		}
		if info := settled(m); info.State != app.UpdateReady || info.LastFailure != nil || installed(exe) != "a" || m.state.refuses(digest("/a")) {
			t.Fatalf("retried: file=%q, %+v", installed(exe), info)
		}
	})
	t.Run("decline survives installing an intermediate release", func(t *testing.T) {
		m, exe := start()
		now := time.Now()
		m.now = func() time.Time { return now }
		m.try = func(_ context.Context, _ string, r selfupdate.Release) error {
			if r.Built == 300 {
				return &trialError{reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED}
			}
			return nil
		}
		publish(300, "3", "/a", true)
		m.CheckUpdate()
		if settled(m).LastFailure.GetRetryMs() != now.Add(24*time.Hour).UnixMilli() {
			t.Fatal("missing original wait")
		}
		publish(200, "2", "/b", true)
		m.CheckUpdate()
		if settled(m); installed(exe) != "b" {
			t.Fatal("intermediate release was blocked")
		}
		publish(300, "3", "/a", true)
		for _, manual := range []bool{false, true} {
			reloaded, file := start()
			state, err := loadUpdateState(m.dir, 200)
			if err != nil {
				t.Fatal(err)
			}
			reloaded.state = state
			reloaded.updater.Built, reloaded.info.Built = 200, 200
			reloaded.info.Version = "2"
			at := now.Add(24*time.Hour - time.Second)
			reloaded.now = func() time.Time { return at }
			reloaded.CheckUpdate()
			if settled(reloaded); installed(file) != "old" {
				t.Fatal("automatic install before the deadline")
			}
			if manual {
				if _, err := reloaded.InstallUpdate(t.Context(), ""); err != nil {
					t.Fatal(err)
				}
			} else {
				at = at.Add(time.Second)
				reloaded.CheckUpdate()
			}
			if settled(reloaded); installed(file) != "a" {
				t.Fatalf("retry blocked, manual=%v", manual)
			}
		}
	})
	t.Run("decline waits from last manual attempt through recheck", func(t *testing.T) {
		publish(200, "2.0.0", "/a", true)
		m, _ := start()
		now := time.Now()
		m.now = func() time.Time { return now }
		tried := 0
		m.try = func(context.Context, string, selfupdate.Release) error {
			tried++
			return &trialError{reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_DECLINED}
		}
		for range 2 {
			now = now.Add(time.Hour)
			if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
				t.Fatal(err)
			}
			if info := settled(m); info.LastFailure.GetRetryMs() != now.Add(24*time.Hour).UnixMilli() {
				t.Errorf("manual decline: %v", info.LastFailure)
			}
		}
		state, err := loadUpdateState(m.dir, 100)
		if err != nil || state.waits(digest("/a"), now.Add(-time.Hour)) || state.waits(digest("/b"), now) {
			t.Fatalf("clock rollback or different digest: %v", err)
		}
		m.state = state
		now = now.Add(23*time.Hour + 31*time.Minute)
		publish(300, "3.0.0", "/b", true)
		m.reserve = func(context.Context) (func(), error) {
			publish(200, "2.0.0", "/a", true)
			return func() {}, nil
		}
		m.CheckUpdate()
		if info := settled(m); tried != 2 || info.State != app.UpdateIdle || info.Available != "2.0.0" {
			t.Fatalf("early automatic retry: %d %+v", tried, info)
		}
		now = now.Add(29 * time.Minute)
		m.CheckUpdate()
		if settled(m); tried != 3 {
			t.Fatal("no retry at 24 hours")
		}
	})
	t.Run("failure follows offered digest", func(t *testing.T) {
		m, _ := start()
		m.info.AutoCheck = false
		for _, path := range []string{"/a", "/b"} {
			publish(200, "2.0.0", path)
			m.CheckUpdate()
			if info := settled(m); info.LastFailure != nil {
				t.Errorf("another package: %v", info.LastFailure)
			}
			m.try = func(context.Context, string, selfupdate.Release) error {
				if path == "/a" {
					return &trialError{reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED}
				}
				return &trialError{reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE}
			}
			if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
				t.Fatal(err)
			}
			settled(m)
		}
		publish(200, "2.0.0", "/a", true)
		inspection, _, _, err := m.InspectUpdate(t.Context(), true)
		m.CheckUpdate()
		for _, info := range []app.UpdateInfo{inspection, settled(m)} {
			failure := info.LastFailure
			if err != nil || !failure.GetRequired() || !failure.GetRefused() || failure.GetReason() != apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_CRASHED {
				t.Errorf("restored release: %v %v", failure, err)
			}
		}
	})
	t.Run("a troubled machine tries again later", func(t *testing.T) {
		publish(200, "2.0.0", "/a", true)
		m, _ := start()
		now := time.UnixMilli(1_000_000_000_000)
		m.now = func() time.Time { return now }
		tried := 0
		m.try = func(context.Context, string, selfupdate.Release) error {
			tried++
			return &trialError{version: "2.0.0", reason: apppb.UpdateFailureReason_UPDATE_FAILURE_REASON_NO_SPACE}
		}
		// Checked hourly, it is tried at once, then 1, 2 and 4 hours apart.
		for hour, want := range []int{1, 2, 2, 3, 3, 3, 3, 4} {
			m.CheckUpdate()
			if info := settled(m); tried != want || info.AvailableRefused || info.LastFailure.GetRetryMs() == 0 {
				t.Fatalf("hour %d: tried %d times, not %d: %+v", hour, tried, want, info)
			}
			now = now.Add(time.Hour)
		}
		if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		if settled(m); tried != 5 {
			t.Fatal("a person had to wait too")
		}
	})

	for _, test := range []struct {
		name                                         string
		built                                        int64
		required, auto, tampered, unsigned, installs bool
	}{
		{name: "required", built: 200, required: true, auto: true, installs: true},
		{name: "optional", built: 200, auto: true},
		{name: "checks off", built: 200, required: true},
		{name: "older required", built: 99, required: true, auto: true},
		{name: "equal required", built: 100, required: true, auto: true},
		{name: "tampered required", built: 200, auto: true, tampered: true},
		{name: "unsigned required", built: 200, required: true, auto: true, unsigned: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			publish(test.built, "2.0.0", "/a", test.required)
			if test.tampered || test.unsigned {
				var env map[string]string
				if err := json.Unmarshal(*envelope.Load(), &env); err != nil {
					t.Fatal(err)
				}
				manifest, _ := base64.StdEncoding.DecodeString(env["manifest"])
				manifest = bytes.Replace(manifest, []byte(`"required":false`), []byte(`"required":true`), 1)
				env["manifest"] = base64.StdEncoding.EncodeToString(manifest)
				if test.unsigned {
					delete(env, "signature")
				}
				b, _ := json.Marshal(env)
				envelope.Store(&b)
			}
			m, exe := start()
			m.info.AutoCheck = test.auto
			var audits, restarts int
			m.audit = func(version string) error { audits++; return nil }
			m.restart = func() { restarts++ }
			m.CheckUpdate()
			info := settled(m)
			if test.installs {
				if installed(exe) != "a" || info.State != app.UpdateReady || audits != 1 || restarts != 1 {
					t.Fatalf("required install: file=%q, state=%+v, audits=%d, restarts=%d", installed(exe), info, audits, restarts)
				}
			} else if installed(exe) != "old" || audits != 0 || restarts != 0 {
				t.Fatalf("unwanted install: file=%q, state=%+v, audits=%d, restarts=%d", installed(exe), info, audits, restarts)
			}
		})
	}
}

func tarred(t *testing.T, content string) []byte {
	t.Helper()
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	w := tar.NewWriter(gz)
	if err := w.WriteHeader(&tar.Header{Name: "vandra", Mode: 0o755, Size: int64(len(content)), Typeflag: tar.TypeReg}); err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write([]byte(content))
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// stalledManifest answers no request until it is given up.
type stalledManifest struct{}

func (stalledManifest) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// An install looks again for the release published before it takes it:
// a manifest that never comes holds the Node's update reservation only
// as long as a check would wait, not the install's limit.
func TestAnInstallsStalledRecheckLetsTheReservationGo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := newUpdateManager(t.Context(), t.TempDir(), 100, UpdateConfig{Version: "1.0.0"}, slog.New(slog.DiscardHandler), func(app.UpdateInfo) {})
		m.updater.Client = &http.Client{Transport: stalledManifest{}}
		m.info.Unsupported, m.info.Available = "", "2.0.0"
		var released atomic.Bool
		m.reserve = func(context.Context) (func(), error) { return func() { released.Store(true) }, nil }
		if _, err := m.InstallUpdate(t.Context(), ""); err != nil {
			t.Fatal(err)
		}
		time.Sleep(updateCheckTimeout)
		synctest.Wait()
		if !released.Load() {
			t.Fatal("a stalled recheck still holds the reservation")
		}
		m.Close()
		if m.info.State != app.UpdateError {
			t.Fatalf("after a stalled recheck: %+v", m.info)
		}
	})
}
