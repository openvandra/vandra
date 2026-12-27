//go:build linux || darwin

package agyacp

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	_ "modernc.org/sqlite"
)

func seedSessionSQLite(t *testing.T, dbPath string, rows []string, keepWAL bool) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "_pragma=journal_mode(WAL)&_pragma=synchronous(FULL)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	if keepWAL {
		if _, err := db.Exec(`PRAGMA wal_autocheckpoint = 0`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO messages(body) VALUES (?)`, r); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
	}
	if keepWAL {
		if _, err := os.Stat(dbPath + "-wal"); err != nil {
			_ = db.Close()
			t.Fatalf("expected WAL file beside %s: %v", dbPath, err)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
}

func readSessionSQLiteRows(t *testing.T, dbPath string) []string {
	t.Helper()
	u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	rows, err := db.Query(`SELECT body FROM messages ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func seedTranscript(t *testing.T, pluginDir, native, accountID string) {
	t.Helper()
	tr := acpagent.SavedTranscript(pluginDir, native).Path
	if err := os.MkdirAll(filepath.Dir(tr), 0o700); err != nil {
		t.Fatal(err)
	}
	line := `{"id":"1"}` + "\n"
	if accountID != "" {
		line = `{"id":"1","account":"` + accountID + `"}` + "\n"
	}
	if err := os.WriteFile(tr, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTransferTestAgentAt(t *testing.T, pluginDir, realHome, holdsDir string) (*Agent, string) {
	t.Helper()
	defaultCLI := filepath.Join(realHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(defaultCLI, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := New(t.Context(), Config{
		Path:  "/nonexistent/agy",
		Dir:   pluginDir,
		Home:  defaultCLI,
		Holds: holdsDir,
		Env:   []string{"HOME=" + realHome},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, defaultCLI
}

func newTransferTestAgent(t *testing.T) (*Agent, string, string) {
	t.Helper()
	pluginDir := t.TempDir()
	realHome := t.TempDir()
	a, defaultCLI := newTransferTestAgentAt(t, pluginDir, realHome, "")
	return a, pluginDir, defaultCLI
}

func prepareSignedInAccount(t *testing.T, pluginDir, id, email string) string {
	t.Helper()
	home := filepath.Join(pluginDir, "accounts", id, "home")
	writeSyntheticToken(t, home, email, "tok-"+id)
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func mustCompleteTransfer(t *testing.T, a *Agent, native, fromID, toID string) {
	t.Helper()
	if err := a.AccountTransfer(t.Context(), native, fromID, toID); err != nil {
		t.Fatalf("AccountTransfer(%s, %q->%q): %v", native, fromID, toID, err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, fromID, toID, true); err != nil {
		t.Fatalf("AccountTransferFinish(%s, %q->%q): %v", native, fromID, toID, err)
	}
}

func TestAccountTransferWhitelistSQLiteWALAndPermissions(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "11111111-2222-3333-4444-555555555555"
	seedTranscript(t, pluginDir, native, idA)

	dbA := filepath.Join(cliA, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(dbA), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: dbA, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	liveDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = liveDB.Close() }()
	if _, err := liveDB.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := liveDB.Exec(`INSERT INTO messages(body) VALUES ('turn-1-base'), ('turn-2-wal')`); err != nil {
		t.Fatal(err)
	}

	brainFileA := filepath.Join(cliA, "brain", native, "sub", "plan.md")
	if err := os.MkdirAll(filepath.Dir(brainFileA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainFileA, []byte("step 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	annA := filepath.Join(cliA, "annotations", native+".pbtxt")
	if err := os.MkdirAll(filepath.Dir(annA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(annA, []byte("ok\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Decoys in A that MUST NOT be copied.
	for rel, body := range map[string]string{
		"settings.json":             `{"from":"A"}`,
		"conversation_summaries.db": "summary-A",
		"conversations/other.db":    "other-session",
	} {
		p := filepath.Join(cliA, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cliB, "settings.json"), []byte(`{"from":"B"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	tokBBefore, err := os.ReadFile(filepath.Join(cliB, oauthTokenFile))
	if err != nil {
		t.Fatal(err)
	}

	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("AccountTransfer: %v", err)
	}

	dbB := filepath.Join(cliB, "conversations", native+".db")
	if got := readSessionSQLiteRows(t, dbB); !slices.Equal(got, []string{"turn-1-base", "turn-2-wal"}) {
		t.Fatalf("target DB rows = %v", got)
	}
	if fi, err := os.Lstat(dbB); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("target DB perm = %v, err = %v", fi.Mode().Perm(), err)
	}
	brainFileB := filepath.Join(cliB, "brain", native, "sub", "plan.md")
	if b, err := os.ReadFile(brainFileB); err != nil || string(b) != "step 1" {
		t.Fatalf("target brain file = %q, %v", b, err)
	}
	if bfi, err := os.Lstat(brainFileB); err != nil || bfi.Mode().Perm() != 0o600 {
		t.Fatalf("target brain file perm = %v, %v", bfi.Mode().Perm(), err)
	}
	if dfi, err := os.Lstat(filepath.Dir(brainFileB)); err != nil || dfi.Mode().Perm() != 0o700 {
		t.Fatalf("target brain dir perm = %v, %v", dfi.Mode().Perm(), err)
	}
	if b, err := os.ReadFile(filepath.Join(cliB, "annotations", native+".pbtxt")); err != nil || string(b) != "ok\n" {
		t.Fatalf("target annotations = %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(cliB, "settings.json")); err != nil || string(b) != `{"from":"B"}` {
		t.Fatalf("target settings overwritten: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(cliB, oauthTokenFile)); err != nil || string(b) != string(tokBBefore) {
		t.Fatal("target token overwritten")
	}
	for _, absent := range []string{"conversation_summaries.db", "conversations/other.db"} {
		if _, err := os.Lstat(filepath.Join(cliB, filepath.FromSlash(absent))); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s was copied to target", absent)
		}
	}
	if _, err := os.Lstat(dbA); err != nil {
		t.Fatalf("source DB missing: %v", err)
	}

	idC := uri.NewID().String()
	if ok, settle := a.checkSessionOwner(native, idA); !ok || !settle {
		t.Fatalf("before finish: A=(%v,%v), want (true,true)", ok, settle)
	}
	if ok, settle := a.checkSessionOwner(native, idB); !ok || !settle {
		t.Fatalf("before finish: B=(%v,%v), want (true,true)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idC); ok {
		t.Fatal("unrelated account C authorized")
	}

	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatalf("AccountTransferFinish: %v", err)
	}
	if ok, settle := a.checkSessionOwner(native, idB); !ok || settle {
		t.Fatalf("after commit: B=(%v,%v), want (true,false)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idA); ok {
		t.Fatal("old account A remained authorized")
	}
}

func TestAccountTransferWALWithoutSHMFallback(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "wal-no-shm-session"
	seedTranscript(t, pluginDir, native, idA)

	dbA := filepath.Join(cliA, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(dbA), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: dbA, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO messages(body) VALUES ('wal-frame-only')`); err != nil {
		t.Fatal(err)
	}
	rawDB, err := os.ReadFile(dbA)
	if err != nil {
		t.Fatal(err)
	}
	rawWAL, err := os.ReadFile(dbA + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if err := os.WriteFile(dbA, rawDB, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dbA+"-wal", rawWAL, 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(dbA + "-shm")

	mustCompleteTransfer(t, a, native, idA, idB)
	if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); !slices.Equal(got, []string{"wal-frame-only"}) {
		t.Fatalf("got rows = %v", got)
	}
	if _, err := os.Lstat(dbA + "-shm"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transfer created -shm in source: %v", err)
	}
}

func TestAccountTransferRejectsSymlinksAndBadNativeIDs(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	_ = prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	for _, bad := range []string{"", "../escape", "a/b", ".hidden", "has space"} {
		if err := a.AccountTransfer(t.Context(), bad, idA, idB); err == nil {
			t.Errorf("accepted invalid native id %q", bad)
		}
	}

	native := "sym-brain-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"hi"}, false)
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	brainDir := filepath.Join(cliA, "brain", native)
	if err := os.MkdirAll(brainDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(brainDir, "leak.txt")); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("expected symlink rejection, got %v", err)
	}

	nativeDB := "sym-db-session"
	seedTranscript(t, pluginDir, nativeDB, idA)
	if err := os.Symlink(outside, filepath.Join(cliA, "conversations", nativeDB+".db")); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransfer(t.Context(), nativeDB, idA, idB); err == nil {
		t.Fatal("accepted symlinked source DB")
	}
}

func TestAccountTransferCollisionRoundTripPreservationAndConflictRefusal(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "roundtrip-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"t1-on-A"}, false)
	if err := os.MkdirAll(filepath.Join(cliA, "brain", native), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliA, "brain", native, "fromA.md"), []byte("artifact-A"), 0o600); err != nil {
		t.Fatal(err)
	}

	mustCompleteTransfer(t, a, native, idA, idB)

	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"t2-on-B"}, false)
	if err := os.WriteFile(filepath.Join(cliB, "brain", native, "fromB.md"), []byte("artifact-B"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(cliB, "brain", native, "fromA.md"))

	mustCompleteTransfer(t, a, native, idB, idA)
	if got := readSessionSQLiteRows(t, filepath.Join(cliA, "conversations", native+".db")); !slices.Equal(got, []string{"t1-on-A", "t2-on-B"}) {
		t.Fatalf("A rows after B->A = %v", got)
	}
	if b, err := os.ReadFile(filepath.Join(cliA, "brain", native, "fromB.md")); err != nil || string(b) != "artifact-B" {
		t.Fatalf("A missing fromB.md: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(cliA, "brain", native, "fromA.md")); err != nil || string(b) != "artifact-A" {
		t.Fatalf("A lost unmodified fromA.md: %q, %v", b, err)
	}

	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"rogue-on-B"}, false)
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("expected conflict refusal on diverged target, got %v", err)
	}

	native2 := "untracked-conflict"
	seedTranscript(t, pluginDir, native2, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native2+".db"), []string{"src"}, false)
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native2+".db"), []string{"dst"}, false)
	if err := a.AccountTransfer(t.Context(), native2, idA, idB); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("expected conflicting refusal, got %v", err)
	}
}

func TestAccountTransferRoundTripAcrossWALCheckpoint(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "wal-roundtrip-session"
	seedTranscript(t, pluginDir, native, idA)
	dbA := filepath.Join(cliA, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(dbA), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: dbA, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	liveA, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := liveA.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		_ = liveA.Close()
		t.Fatal(err)
	}
	if _, err := liveA.Exec(`INSERT INTO messages(body) VALUES ('t1-wal-on-A')`); err != nil {
		_ = liveA.Close()
		t.Fatal(err)
	}

	mustCompleteTransfer(t, a, native, idA, idB)
	if err := liveA.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dbA + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected A's -wal to be checkpointed away, err=%v", err)
	}

	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"t2-on-B"}, false)
	mustCompleteTransfer(t, a, native, idB, idA)
	if got := readSessionSQLiteRows(t, dbA); !slices.Equal(got, []string{"t1-wal-on-A", "t2-on-B"}) {
		t.Fatalf("A rows after A->B->A = %v", got)
	}
}

func TestAccountTransferPreservesUserTransferDirs(t *testing.T) {
	pluginDir, realHome := t.TempDir(), t.TempDir()
	defaultCLI := filepath.Join(realHome, ".gemini", "antigravity-cli")
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")

	for _, cliDir := range []string{defaultCLI, cliA} {
		notesFile := filepath.Join(cliDir, ".transfer-notes", "todo.txt")
		if err := os.MkdirAll(filepath.Dir(notesFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(notesFile, []byte("keep my notes"), 0o600); err != nil {
			t.Fatal(err)
		}
		seedSessionSQLite(t, filepath.Join(cliDir, "conversations", "other-live.db"), []string{"live-new"}, false)
		seedSessionSQLite(t, filepath.Join(cliDir, ".transfer-backup-old", "conversations", "other-live.db"), []string{"stale-old"}, false)
	}

	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	native := "user-dir-safe-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"t1"}, false)
	mustCompleteTransfer(t, a, native, idA, "")
	mustCompleteTransfer(t, a, native, "", idA)

	for _, cliDir := range []string{defaultCLI, cliA} {
		if b, err := os.ReadFile(filepath.Join(cliDir, ".transfer-notes", "todo.txt")); err != nil || string(b) != "keep my notes" {
			t.Fatalf("%s/.transfer-notes corrupted: %q, %v", cliDir, b, err)
		}
		if got := readSessionSQLiteRows(t, filepath.Join(cliDir, "conversations", "other-live.db")); !slices.Equal(got, []string{"live-new"}) {
			t.Fatalf("%s live other-live.db modified: %v", cliDir, got)
		}
		if _, err := os.Stat(filepath.Join(cliDir, ".transfer-backup-old", "conversations", "other-live.db")); err != nil {
			t.Fatalf("%s/.transfer-backup-old removed: %v", cliDir, err)
		}
	}
}

// Helper subprocess invoked to simulate abrupt SIGKILL at each transfer step.
func TestTransferCrashHelper(t *testing.T) {
	mode := os.Getenv("VANDRA_TRANSFER_CRASH_MODE")
	if mode == "" {
		return
	}
	a, _ := newTransferTestAgentAt(t,
		os.Getenv("VANDRA_TRANSFER_PLUGIN_DIR"),
		os.Getenv("VANDRA_TRANSFER_REAL_HOME"),
		"",
	)
	native := os.Getenv("VANDRA_TRANSFER_NATIVE")
	fromID := os.Getenv("VANDRA_TRANSFER_FROM")
	toID := os.Getenv("VANDRA_TRANSFER_TO")
	killSelf := func() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Second)
	}

	switch mode {
	case "staging", "prepared":
		a.onTransferPhase = func(phase, _ string) error {
			if phase == mode {
				killSelf()
			}
			return nil
		}
		_ = a.AccountTransfer(t.Context(), native, fromID, toID)
	case "mid-install-after-db":
		a.onAfterInstallFile = func(rel string) error {
			if strings.HasPrefix(rel, "conversations/") {
				killSelf()
			}
			return nil
		}
		_ = a.AccountTransfer(t.Context(), native, fromID, toID)
	case "before-commit-record":
		a.onBeforeCommitRecord = func(string) error {
			killSelf()
			return nil
		}
		_ = a.AccountTransfer(t.Context(), native, fromID, toID)
	case "cleaning":
		if err := a.AccountTransfer(t.Context(), native, fromID, toID); err != nil {
			t.Fatal(err)
		}
		a.onTransferPhase = func(phase, _ string) error {
			if phase == string(stateCleaning) {
				killSelf()
			}
			return nil
		}
		_ = a.AccountTransferFinish(t.Context(), native, fromID, toID, true)
	default:
		t.Fatalf("unknown crash mode %q", mode)
	}
}

func runCrashSubprocess(t *testing.T, mode, pluginDir, realHome, native, fromID, toID string) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestTransferCrashHelper$")
	cmd.Env = append(os.Environ(),
		"VANDRA_TRANSFER_CRASH_MODE="+mode,
		"VANDRA_TRANSFER_PLUGIN_DIR="+pluginDir,
		"VANDRA_TRANSFER_REAL_HOME="+realHome,
		"VANDRA_TRANSFER_NATIVE="+native,
		"VANDRA_TRANSFER_FROM="+fromID,
		"VANDRA_TRANSFER_TO="+toID,
	)
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("crash subprocess (%s) exited 0 unexpectedly:\n%s", mode, out)
	}
}

// If user edits a target file AFTER a crash while
// state==prepared, roll-forward recovery MUST stop, keep BOTH the user's edit
// and the staged file intact, and report a conflict (never delete or overwrite).
func TestAccountTransferRollForwardPreservesUserEditConflict(t *testing.T) {
	pluginDir, realHome := t.TempDir(), t.TempDir()
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "user-edit-conflict"

	seed, defaultCLI := newTransferTestAgentAt(t, pluginDir, realHome, "")
	seedTranscript(t, pluginDir, native, "")
	seedSessionSQLite(t, filepath.Join(defaultCLI, "conversations", native+".db"), []string{"v1"}, false)
	notesDef := filepath.Join(defaultCLI, "brain", native, "notes.md")
	if err := os.MkdirAll(filepath.Dir(notesDef), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notesDef, []byte("v1-notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	// default -> A leaves v1 in default.
	mustCompleteTransfer(t, seed, native, "", idA)
	seed.Close()

	// Update A to v2, switch A -> default, and SIGKILL right after DB moves
	// (while notes.md is still v1 and state is prepared).
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
	if err := os.WriteFile(filepath.Join(cliA, "brain", native, "notes.md"), []byte("v2-notes"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCrashSubprocess(t, "mid-install-after-db", pluginDir, realHome, native, idA, "")

	// Before restart, user edits notes.md in defaultCLI to a third version!
	if err := os.WriteFile(notesDef, []byte("user-v3-edit"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Restart fresh Agent: recovery must keep user-v3-edit AND staged v2-notes,
	// and retrying transfer for this session must report a clear conflict.
	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	if b, err := os.ReadFile(notesDef); err != nil || string(b) != "user-v3-edit" {
		t.Fatalf("user edit lost on recovery: %q, %v", b, err)
	}
	err := a.AccountTransfer(t.Context(), native, idA, "")
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict error, got %v", err)
	}
	rec, ok, rerr := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
	if rerr != nil || !ok || rec.Active == nil {
		t.Fatalf("expected active record preserved on conflict: %+v, %v", rec, rerr)
	}
	stagedNotes := filepath.Join(defaultCLI, rec.Active.StageDir, "brain", native, "notes.md")
	if b, err := os.ReadFile(stagedNotes); err != nil || string(b) != "v2-notes" {
		t.Fatalf("staged copy not preserved on conflict: %q, %v", b, err)
	}
}

// Single atomic commit of new
// snapshot + stateCleaning eliminates any gap; after recovery + source chat,
// retrying A -> B succeeds cleanly.
func TestAccountTransferSingleAtomicCommitAndRetryAfterSourceChat(t *testing.T) {
	pluginDir, realHome := t.TempDir(), t.TempDir()
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
	native := "atomic-commit-retry"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

	// A -> B -> A seeds B with v1.
	seed, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	mustCompleteTransfer(t, seed, native, idA, idB)
	mustCompleteTransfer(t, seed, native, idB, idA)
	seed.Close()

	// Advance A to v2 and SIGKILL right after files moved, BEFORE the single
	// atomic commit of Accounts[B] + stateCleaning.
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
	runCrashSubprocess(t, "before-commit-record", pluginDir, realHome, native, idA, idB)

	// Before restart: Active is still prepared and Accounts[B] is still v1.
	recPath := filepath.Join(pluginDir, transfersDirName, native+".json")
	beforeRec, ok, err := readTransferRecord(recPath)
	if err != nil || !ok || beforeRec.Active == nil || beforeRec.Active.State != statePrepared {
		t.Fatalf("before restart: %+v, %v", beforeRec, err)
	}

	// Restart fresh Agent: recovery rolls forward (all files already match
	// AfterHash -> skip), atomically commits Accounts[B] = v2 + cleans stageDir.
	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); !slices.Equal(got, []string{"v1", "v2"}) {
		t.Fatalf("B rows after roll-forward = %v, want [v1 v2]", got)
	}

	// BoltDB stayed on A: A settles ownership, chats turn v3, and retries A -> B!
	a.settlePendingOwnership(t.Context(), native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v3"}, false)
	mustCompleteTransfer(t, a, native, idA, idB)
	if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); !slices.Equal(got, []string{"v1", "v2", "v3"}) {
		t.Fatalf("B rows after source chat + retry = %v, want [v1 v2 v3]", got)
	}
}

// Valid filenames with ".." (e.g. draft..md) work on
// write and recovery; ".." components are rejected; an unrecoverable conflict on
// one session NEVER blocks unrelated sessions on any accounts.
func TestAccountTransferDoubleDotFilenameAndPerSessionIsolation(t *testing.T) {
	if !validTransferRel("s1", "brain/s1/draft..md") || !validTransferRel("s1", "brain/s1/sub/a..b.txt") {
		t.Fatal("validTransferRel rejected legal double-dot filename")
	}
	for _, bad := range []string{"brain/s1/../escape", "brain/s1/./x", "brain/s1//x", "brain/other/x", "../conversations/s1.db"} {
		if validTransferRel("s1", bad) {
			t.Errorf("validTransferRel accepted illegal path %q", bad)
		}
	}
	if validStageDir("0123456789abcdef", "brain") || validStageDir("bad", ".transfer-bad") || !validStageDir("0123456789abcdef", ".transfer-0123456789abcdef") {
		t.Fatal("validStageDir failed validation")
	}

	pluginDir, realHome := t.TempDir(), t.TempDir()
	idA, idB := uri.NewID().String(), uri.NewID().String()
	idC, idD := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
	cliC := prepareSignedInAccount(t, pluginDir, idC, "c@example.com")
	cliD := prepareSignedInAccount(t, pluginDir, idD, "d@example.com")

	// 1. Session with brain/s1/draft..md interrupted at prepared -> recovers cleanly!
	s1 := "double-dot-session"
	seedTranscript(t, pluginDir, s1, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s1+".db"), []string{"d1"}, false)
	draftA := filepath.Join(cliA, "brain", s1, "draft..md")
	if err := os.MkdirAll(filepath.Dir(draftA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(draftA, []byte("draft body"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCrashSubprocess(t, "prepared", pluginDir, realHome, s1, idA, idB)

	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	if b, err := os.ReadFile(filepath.Join(cliB, "brain", s1, "draft..md")); err != nil || string(b) != "draft body" {
		t.Fatalf("draft..md not recovered: %q, %v", b, err)
	}
	a.Close()

	// 2. Break sBroken with an external target edit conflict: another session s2
	//    (C -> D) and s3 (A -> B) MUST still transfer normally!
	sBroken := "broken-session"
	seedTranscript(t, pluginDir, sBroken, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", sBroken+".db"), []string{"b1"}, false)
	noteA := filepath.Join(cliA, "brain", sBroken, "note.md")
	if err := os.MkdirAll(filepath.Dir(noteA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noteA, []byte("from-A"), 0o600); err != nil {
		t.Fatal(err)
	}
	runCrashSubprocess(t, "mid-install-after-db", pluginDir, realHome, sBroken, idA, idB)
	noteB := filepath.Join(cliB, "brain", sBroken, "note.md")
	if err := os.MkdirAll(filepath.Dir(noteB), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noteB, []byte("external-conflict"), 0o600); err != nil {
		t.Fatal(err)
	}

	a2, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	if err := a2.AccountTransfer(t.Context(), sBroken, idA, idB); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("expected conflict on sBroken, got %v", err)
	}

	s2 := "other-session-cd"
	seedTranscript(t, pluginDir, s2, idC)
	seedSessionSQLite(t, filepath.Join(cliC, "conversations", s2+".db"), []string{"ok-cd"}, false)
	mustCompleteTransfer(t, a2, s2, idC, idD)
	if got := readSessionSQLiteRows(t, filepath.Join(cliD, "conversations", s2+".db")); !slices.Equal(got, []string{"ok-cd"}) {
		t.Fatalf("s2 rows = %v", got)
	}

	s3 := "other-session-ab"
	seedTranscript(t, pluginDir, s3, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s3+".db"), []string{"ok-ab"}, false)
	mustCompleteTransfer(t, a2, s3, idA, idB)
	if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", s3+".db")); !slices.Equal(got, []string{"ok-ab"}) {
		t.Fatalf("s3 rows = %v", got)
	}
}

// A SQLite DB larger than maxBrainBytes is hashed
// streamingly on both install and recovery without hitting the brain size cap.
func TestAccountTransferLargeDBStreamsBeyondBrainLimit(t *testing.T) {
	origLimit := maxBrainBytes
	maxBrainBytes = 1024 // smaller than a ~16 KiB SQLite DB
	t.Cleanup(func() { maxBrainBytes = origLimit })

	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "large-db-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{strings.Repeat("x", 4096)}, false)
	brainA := filepath.Join(cliA, "brain", native, "small.md")
	if err := os.MkdirAll(filepath.Dir(brainA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainA, []byte("small"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Interrupt right after DB moves into B (before small.md moves).
	a.onAfterInstallFile = func(rel string) error {
		if strings.HasPrefix(rel, "conversations/") {
			return errors.New("simulated mid-install interruption")
		}
		return nil
	}
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil {
		t.Fatal("expected simulated interruption")
	}
	a.onAfterInstallFile = nil

	// Confirm the installed SQLite DB actually exceeds maxBrainBytes.
	fi, err := os.Stat(filepath.Join(cliB, "conversations", native+".db"))
	if err != nil || fi.Size() <= maxBrainBytes {
		t.Fatalf("expected DB size (%d) > maxBrainBytes (%d)", fi.Size(), maxBrainBytes)
	}

	// Recovery must stream-hash the DB without hitting maxBrainBytes and roll forward small.md.
	a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
	if b, err := os.ReadFile(filepath.Join(cliB, "brain", native, "small.md")); err != nil || string(b) != "small" {
		t.Fatalf("recovery did not roll forward small.md after large DB: %q, %v", b, err)
	}
	if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(got) != 1 || len(got[0]) != 4096 {
		t.Fatalf("large DB rows lost: %d", len(got))
	}
	_ = a2
}

// Deleting an idle target account discards any
// unfinished transfer record targeting it, leaves source data intact, and
// never blocks switching the session or other sessions.
func TestAccountTransferDeletedTargetAccountDiscardsRecord(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	idC, idD := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	_ = prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
	cliC := prepareSignedInAccount(t, pluginDir, idC, "c@example.com")
	cliD := prepareSignedInAccount(t, pluginDir, idD, "d@example.com")

	s1 := "deleted-target-session"
	seedTranscript(t, pluginDir, s1, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s1+".db"), []string{"keep-me"}, false)

	// Simulate disk-full failure right before committing record after install.
	a.onBeforeCommitRecord = func(string) error { return errors.New("disk full") }
	if err := a.AccountTransfer(t.Context(), s1, idA, idB); err == nil {
		t.Fatal("expected commit failure")
	}
	a.onBeforeCommitRecord = nil

	// Delete idle target account B in the same process.
	if err := a.AccountDelete(t.Context(), idB); err != nil {
		t.Fatalf("AccountDelete(B): %v", err)
	}

	// 1. Another session C -> D switches cleanly.
	s2 := "other-after-delete"
	seedTranscript(t, pluginDir, s2, idC)
	seedSessionSQLite(t, filepath.Join(cliC, "conversations", s2+".db"), []string{"cd-ok"}, false)
	mustCompleteTransfer(t, a, s2, idC, idD)
	if got := readSessionSQLiteRows(t, filepath.Join(cliD, "conversations", s2+".db")); !slices.Equal(got, []string{"cd-ok"}) {
		t.Fatalf("s2 rows = %v", got)
	}

	// 2. s1's source data on A is untouched and s1 can switch cleanly to C!
	if got := readSessionSQLiteRows(t, filepath.Join(cliA, "conversations", s1+".db")); !slices.Equal(got, []string{"keep-me"}) {
		t.Fatalf("source A modified: %v", got)
	}
	mustCompleteTransfer(t, a, s1, idA, idC)
	if got := readSessionSQLiteRows(t, filepath.Join(cliC, "conversations", s1+".db")); !slices.Equal(got, []string{"keep-me"}) {
		t.Fatalf("s1 rows on C = %v", got)
	}

	// 3. Also test lazy recovery when target account directory was deleted
	//    externally while a record was still active (before restart).
	idE := uri.NewID().String()
	_ = prepareSignedInAccount(t, pluginDir, idE, "e@example.com")
	a.onBeforeCommitRecord = func(string) error { return errors.New("disk full 2") }
	if err := a.AccountTransfer(t.Context(), s1, idC, idE); err == nil {
		t.Fatal("expected second commit failure")
	}
	a.onBeforeCommitRecord = nil
	if err := os.RemoveAll(filepath.Join(pluginDir, "accounts", idE)); err != nil {
		t.Fatal(err)
	}
	// Restart fresh Agent: lazy recovery discards deleted target E cleanly.
	a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
	mustCompleteTransfer(t, a2, s1, idC, idD)
	if got := readSessionSQLiteRows(t, filepath.Join(cliD, "conversations", s1+".db")); !slices.Equal(got, []string{"keep-me"}) {
		t.Fatalf("s1 rows on D after lazy recovery = %v", got)
	}
}

// Regression test: real SIGKILL at staging (before prepared), mid-install first
// time (rolls forward!), cleaning, and deferred cleanup failure.
func TestAccountTransferRealProcessKillAtEveryPhase(t *testing.T) {
	// 1. Kill during staging (before prepared): exact stage dir reclaimed, target untouched.
	t.Run("kill_staging_reclaims_exact_stage_dir", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-staging"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

		runCrashSubprocess(t, "staging", pluginDir, realHome, native, idA, idB)

		// Stage dir exists right after kill; restart reclaims it and target stays untouched.
		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if _, err := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target DB created after staging kill: %v", err)
		}
		entries, _ := os.ReadDir(cliB)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), transferStagePrefix) {
				t.Fatalf("stage dir %q not reclaimed on restart", e.Name())
			}
		}
		mustCompleteTransfer(t, a, native, idA, idB)
	})

	// 2. Kill mid-install on FIRST-TIME transfer (DB moved, brain still staged):
	//    restart rolls forward brain and completes cleanly!
	t.Run("kill_mid_install_first_time_rolls_forward", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-first-rollfwd"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"first-v1"}, false)
		brainA := filepath.Join(cliA, "brain", native, "plan.md")
		if err := os.MkdirAll(filepath.Dir(brainA), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(brainA, []byte("my plan"), 0o600); err != nil {
			t.Fatal(err)
		}

		runCrashSubprocess(t, "mid-install-after-db", pluginDir, realHome, native, idA, idB)
		if _, err := os.Stat(filepath.Join(cliB, "conversations", native+".db")); err != nil {
			t.Fatalf("expected DB present before restart: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(cliB, "brain", native, "plan.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected brain still staged before restart: %v", err)
		}

		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); !slices.Equal(got, []string{"first-v1"}) {
			t.Fatalf("DB rows after roll-forward = %v", got)
		}
		if b, err := os.ReadFile(filepath.Join(cliB, "brain", native, "plan.md")); err != nil || string(b) != "my plan" {
			t.Fatalf("brain not rolled forward on restart: %q, %v", b, err)
		}
		// Retry A->B also succeeds (idempotent).
		a.settlePendingOwnership(t.Context(), native, idA)
		mustCompleteTransfer(t, a, native, idA, idB)
	})

	// 3. Kill after cleaning hook (committed): restart keeps new history and cleans stage dir.
	t.Run("kill_during_cleaning_keeps_new_history", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-cleaning"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

		seed, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		mustCompleteTransfer(t, seed, native, idA, idB)
		mustCompleteTransfer(t, seed, native, idB, idA)
		seed.Close()

		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
		runCrashSubprocess(t, "cleaning", pluginDir, realHome, native, idA, idB)

		_, _ = newTransferTestAgentAt(t, pluginDir, realHome, "")
		if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); !slices.Equal(got, []string{"v1", "v2"}) {
			t.Fatalf("B rows after cleaning kill = %v, want [v1 v2]", got)
		}
		entries, _ := os.ReadDir(cliB)
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), transferStagePrefix) {
				t.Fatalf("leftover stage dir %q not cleaned", e.Name())
			}
		}
	})

	// 4. Cleanup failure during finish: does not fail usage, retries later without touching live files.
	t.Run("cleanup_failure_retries_later", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "cleanup-retry"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatal(err)
		}
		rec, ok, err := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
		if err != nil || !ok || rec.Active == nil {
			t.Fatalf("expected active cleaning entry: %+v, %v", rec, err)
		}
		stageConv := filepath.Join(cliB, rec.Active.StageDir, "conversations")
		if err := os.WriteFile(filepath.Join(stageConv, "stub"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(stageConv, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(stageConv, 0o700) })

		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatalf("AccountTransferFinish failed on cleanup error: %v", err)
		}
		a.Close()

		if err := os.Chmod(stageConv, 0o700); err != nil {
			t.Fatal(err)
		}
		_, _ = newTransferTestAgentAt(t, pluginDir, realHome, "")
		if got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); !slices.Equal(got, []string{"v1"}) {
			t.Fatalf("B rows = %v", got)
		}
		if _, err := os.Lstat(filepath.Join(cliB, rec.Active.StageDir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("stage dir not cleaned on retry: %v", err)
		}
	})
}

func TestAccountTransferConcurrentIntoSameAndDefaultAccount(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	s1, s2 := "conc-def-s1", "conc-def-s2"
	seedTranscript(t, pluginDir, s1, "")
	seedTranscript(t, pluginDir, s2, idB)
	seedSessionSQLite(t, filepath.Join(defaultCLI, "conversations", s1+".db"), []string{"s1-v1"}, false)
	mustCompleteTransfer(t, a, s1, "", idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s1+".db"), []string{"s1-v2"}, false)
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", s2+".db"), []string{"s2-v1"}, false)

	inPrepared := make(chan struct{})
	releaseS1 := make(chan struct{})
	a.onTransferPhase = func(phase, _ string) error {
		if phase == string(statePrepared) {
			close(inPrepared)
			<-releaseS1
		}
		return nil
	}
	s1Done := make(chan error, 1)
	go func() { s1Done <- a.AccountTransfer(t.Context(), s1, idA, "") }()
	<-inPrepared

	shortCtx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := a.AccountTransfer(shortCtx, s2, idB, ""); err == nil {
		t.Fatal("second concurrent transfer into default did not wait on transfer lock")
	}
	close(releaseS1)
	if err := <-s1Done; err != nil {
		t.Fatalf("s1 transfer: %v", err)
	}
	a.onTransferPhase = nil
	if err := a.AccountTransferFinish(t.Context(), s1, idA, "", true); err != nil {
		t.Fatal(err)
	}
	if got := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", s1+".db")); !slices.Equal(got, []string{"s1-v1", "s1-v2"}) {
		t.Fatalf("s1 rows = %v", got)
	}

	s3 := "conc-def-s3"
	seedTranscript(t, pluginDir, s3, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s3+".db"), []string{"s3-v1"}, false)
	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		if err := a.AccountTransfer(t.Context(), s2, idB, ""); err != nil {
			errs[0] = err
			return
		}
		errs[0] = a.AccountTransferFinish(t.Context(), s2, idB, "", true)
	}()
	go func() {
		defer wg.Done()
		if err := a.AccountTransfer(t.Context(), s3, idA, ""); err != nil {
			errs[1] = err
			return
		}
		errs[1] = a.AccountTransferFinish(t.Context(), s3, idA, "", true)
	}()
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent serialized transfers failed: %v, %v", errs[0], errs[1])
	}
	if got := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", s2+".db")); !slices.Equal(got, []string{"s2-v1"}) {
		t.Fatalf("s2 rows = %v", got)
	}
	if got := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", s3+".db")); !slices.Equal(got, []string{"s3-v1"}) {
		t.Fatalf("s3 rows = %v", got)
	}
}

func TestAccountTransferCheckAccountReadDoesNotBlockUnrelatedSession(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	_ = prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "unrelated-read-ok"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"t1"}, false)

	inPrepared := make(chan struct{})
	release := make(chan struct{})
	a.onTransferPhase = func(phase, _ string) error {
		if phase == string(statePrepared) {
			close(inPrepared)
			<-release
		}
		return nil
	}
	done := make(chan error, 1)
	go func() { done <- a.AccountTransfer(t.Context(), native, idA, idB) }()
	<-inPrepared

	lock, ready, err := a.beginAccountRead(t.Context(), idB, false)
	if err != nil || lock == nil || !ready {
		close(release)
		t.Fatalf("unrelated beginAccountRead during transfer: lock=%v ready=%v err=%v", lock, ready, err)
	}
	releaseAccount(lock)

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("transfer: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatal(err)
	}
}

func TestAccountTransferPureDirLockDoesNotTouchTokens(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	writeSingleToken := func(id, tok string) string {
		dir, err := ensureDirChain(pluginDir, "accounts", id, "home", ".gemini", "antigravity-cli")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, oauthTokenFile), []byte(tok), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	cliA := writeSingleToken(idA, "single-token-A")
	cliB := writeSingleToken(idB, "single-token-B")

	tokenState := func(dir string) ([]string, uint64, uint64) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), oauthTokenFile) {
				names = append(names, e.Name())
			}
		}
		slices.Sort(names)
		fi, err := os.Lstat(filepath.Join(dir, oauthTokenFile))
		if err != nil {
			t.Fatal(err)
		}
		st := fi.Sys().(*syscall.Stat_t)
		return names, st.Ino, uint64(st.Nlink)
	}

	namesABefore, inoABefore, nlinkABefore := tokenState(cliA)
	namesBBefore, inoBBefore, nlinkBBefore := tokenState(cliB)
	if len(namesABefore) != 1 || nlinkABefore != 1 || len(namesBBefore) != 1 || nlinkBBefore != 1 {
		t.Fatalf("unexpected initial token state")
	}

	if err := a.AccountTransfer(t.Context(), "foreign-session", idA, idB); err == nil {
		t.Fatal("expected ownership rejection")
	}
	native := "pure-lock-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"hello"}, false)
	mustCompleteTransfer(t, a, native, idA, idB)

	namesAAfter, inoAAfter, nlinkAAfter := tokenState(cliA)
	namesBAfter, inoBAfter, nlinkBAfter := tokenState(cliB)
	if !slices.Equal(namesABefore, namesAAfter) || inoABefore != inoAAfter || nlinkAAfter != 1 {
		t.Fatalf("source token mutated")
	}
	if !slices.Equal(namesBBefore, namesBAfter) || inoBBefore != inoBAfter || nlinkBAfter != 1 {
		t.Fatalf("target token mutated")
	}

	exLock, err := tryAccountLock(filepath.Join(pluginDir, "accounts", idA), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = exLock.Close() }()
	shortCtx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := a.AccountTransfer(shortCtx, native, idB, idA); err == nil {
		t.Fatal("transfer succeeded while target account held LOCK_EX")
	}
}

func TestAccountTransferQuiesceFailsClosedOnUninspectableHolder(t *testing.T) {
	pluginDir, realHome, holdsDir := t.TempDir(), t.TempDir(), t.TempDir()
	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, holdsDir)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "legacy-holder-check"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"hi"}, false)

	sum := sha256.Sum256([]byte(pluginDir))
	defSock := filepath.Join(holdsDir, hex.EncodeToString(sum[:8]))
	if err := os.WriteFile(defSock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "cannot confirm held session") {
		t.Fatalf("transfer to default with uninspectable holder = %v, want fail-closed error", err)
	}
}

// Regression test: an edit saved to target after the conflict-check scan must
// NOT be recorded as an approved BeforeHash or overwritten during install.
func TestAccountTransferRejectsEditAfterTargetScan(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "edit-after-target-scan"
	seedTranscript(t, pluginDir, native, "")
	seedSessionSQLite(t, filepath.Join(defaultCLI, "conversations", native+".db"), []string{"v1"}, false)
	notesDef := filepath.Join(defaultCLI, "brain", native, "notes.md")
	if err := os.MkdirAll(filepath.Dir(notesDef), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(notesDef, []byte("v1-notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Default -> A seeds A with v1; default keeps v1.
	mustCompleteTransfer(t, a, native, "", idA)

	// Advance A to v2.
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)
	if err := os.WriteFile(filepath.Join(cliA, "brain", native, "notes.md"), []byte("v2-notes"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate user editing default's notes.md to v3 right after conflict-check scan.
	a.onAfterTargetScan = func(string) error {
		return os.WriteFile(notesDef, []byte("v3-user-edit"), 0o600)
	}
	err := a.AccountTransfer(t.Context(), native, idA, "")
	a.onAfterTargetScan = nil
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("AccountTransfer with post-scan user edit = %v, want conflict error", err)
	}

	// Neither notes.md nor the main DB may be overwritten; staged v2 is kept.
	if b, rerr := os.ReadFile(notesDef); rerr != nil || string(b) != "v3-user-edit" {
		t.Fatalf("user edit lost: %q, %v", b, rerr)
	}
	if got := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", native+".db")); !slices.Equal(got, []string{"v1"}) {
		t.Fatalf("target DB overwritten despite notes conflict: %v", got)
	}
	rec, ok, rerr := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
	if rerr != nil || !ok || rec.Active == nil {
		t.Fatalf("expected active record preserved: %+v, %v", rec, rerr)
	}
	if b, rerr := os.ReadFile(filepath.Join(defaultCLI, rec.Active.StageDir, "brain", native, "notes.md")); rerr != nil || string(b) != "v2-notes" {
		t.Fatalf("staged copy not preserved: %q, %v", b, rerr)
	}

	// Restart recovery must also see v3 != v1 and keep both copies intact.
	a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
	if err := a2.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("post-restart recovery = %v, want conflict", err)
	}
	if b, rerr := os.ReadFile(notesDef); rerr != nil || string(b) != "v3-user-edit" {
		t.Fatalf("user edit lost on restart: %q, %v", b, rerr)
	}
}

// Regression test: SQLite main DB and -wal/-shm are verified as a unit before
// any mutation (including sidecars that did not exist at prepare time), and
// interrupting after removing old -wal resumes cleanly.
func TestAccountTransferWALConflictPreservesDBAndResumesAfterWALRemoval(t *testing.T) {
	openWAL := func(t *testing.T, dbPath string) *sql.DB {
		t.Helper()
		u := url.URL{Scheme: "file", Path: dbPath, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
		db, err := sql.Open("sqlite", u.String())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(`CREATE TABLE IF NOT EXISTS messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
			_ = db.Close()
			t.Fatal(err)
		}
		return db
	}

	t.Run("new_wal_created_after_prepare_when_absent_before", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "wal-absent-conflict"
		seedTranscript(t, pluginDir, native, "")
		defDB := filepath.Join(defaultCLI, "conversations", native+".db")
		seedSessionSQLite(t, defDB, []string{"v1"}, false)
		if _, err := os.Lstat(defDB + "-wal"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected no -wal before transfer: %v", err)
		}

		mustCompleteTransfer(t, a, native, "", idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

		// Stop right after statePrepared is persisted, before moving any file.
		a.onTransferPhase = func(phase, _ string) error {
			if phase == string(statePrepared) {
				return errors.New("stop at prepared")
			}
			return nil
		}
		if err := a.AccountTransfer(t.Context(), native, idA, ""); err == nil {
			t.Fatal("expected stop at prepared")
		}
		a.onTransferPhase = nil

		// Resume target DB in WAL mode so new history lands only in -wal while
		// main .db bytes remain identical to BeforeHash.
		beforeRaw, err := hashPath(nil, defDB, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		liveDef := openWAL(t, defDB)
		defer func() { _ = liveDef.Close() }()
		if _, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v2-on-default-wal')`); err != nil {
			t.Fatal(err)
		}
		afterRaw, err := hashPath(nil, defDB, 0, false)
		if err != nil {
			t.Fatal(err)
		}
		if beforeRaw != afterRaw {
			t.Fatalf("expected main .db bytes unchanged during WAL append")
		}

		// Recovery must detect the new -wal BEFORE touching .db and preserve both.
		a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
		if err := a2.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("recovery with unexpected new -wal = %v, want conflict", err)
		}
		if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1", "v2-on-default-wal"}) {
			t.Fatalf("default DB+WAL history corrupted: %v", got)
		}
		rec, ok, rerr := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
		if rerr != nil || !ok || rec.Active == nil {
			t.Fatalf("expected active record preserved: %+v, %v", rec, rerr)
		}
		stagedDB := filepath.Join(defaultCLI, rec.Active.StageDir, "conversations", native+".db")
		if got := readSessionSQLiteRows(t, stagedDB); !slices.Equal(got, []string{"v1", "v2-from-A"}) {
			t.Fatalf("staged DB not preserved: %v", got)
		}
	})

	t.Run("existing_wal_modified_after_prepare_preserves_main_db", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "wal-modified-conflict"
		seedTranscript(t, pluginDir, native, "")
		defDB := filepath.Join(defaultCLI, "conversations", native+".db")
		if err := os.MkdirAll(filepath.Dir(defDB), 0o700); err != nil {
			t.Fatal(err)
		}
		liveDef := openWAL(t, defDB)
		defer func() { _ = liveDef.Close() }()
		if _, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v1-in-wal')`); err != nil {
			t.Fatal(err)
		}

		mustCompleteTransfer(t, a, native, "", idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

		a.onTransferPhase = func(phase, _ string) error {
			if phase == string(statePrepared) {
				return errors.New("stop at prepared")
			}
			return nil
		}
		if err := a.AccountTransfer(t.Context(), native, idA, ""); err == nil {
			t.Fatal("expected stop at prepared")
		}
		a.onTransferPhase = nil

		// Append new history to existing -wal while main .db stays unchanged.
		if _, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v2-wal-update')`); err != nil {
			t.Fatal(err)
		}

		a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
		if err := a2.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("recovery with modified -wal = %v, want conflict", err)
		}
		if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1-in-wal", "v2-wal-update"}) {
			t.Fatalf("default DB overwritten before WAL check: %v", got)
		}
	})

	t.Run("interrupt_after_wal_removal_resumes_cleanly", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "wal-remove-resume"
		seedTranscript(t, pluginDir, native, "")
		defDB := filepath.Join(defaultCLI, "conversations", native+".db")
		if err := os.MkdirAll(filepath.Dir(defDB), 0o700); err != nil {
			t.Fatal(err)
		}
		// Materialize a quiesced database + uncheckpointed -wal with no open writer.
		liveDef := openWAL(t, defDB)
		if _, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v1-in-wal')`); err != nil {
			_ = liveDef.Close()
			t.Fatal(err)
		}
		rawDB, err := os.ReadFile(defDB)
		if err != nil {
			_ = liveDef.Close()
			t.Fatal(err)
		}
		rawWAL, err := os.ReadFile(defDB + "-wal")
		if err != nil {
			_ = liveDef.Close()
			t.Fatal(err)
		}
		if err := liveDef.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(defDB, rawDB, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(defDB+"-wal", rawWAL, 0o600); err != nil {
			t.Fatal(err)
		}

		mustCompleteTransfer(t, a, native, "", idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

		// Interrupt right after removing old -wal, BEFORE renaming .db.
		a.onAfterInstallFile = func(rel string) error {
			if strings.HasSuffix(rel, "-wal") {
				return errors.New("interrupted after wal removal")
			}
			return nil
		}
		err = a.AccountTransfer(t.Context(), native, idA, "")
		a.onAfterInstallFile = nil
		if err == nil || !strings.Contains(err.Error(), "interrupted after wal removal") {
			t.Fatalf("expected interruption after -wal removal, got %v", err)
		}
		if _, statErr := os.Lstat(defDB + "-wal"); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("expected old -wal removed before interruption: %v", statErr)
		}

		// Recovery sees -wal absent (skip) and installs staged .db cleanly.
		_, _ = newTransferTestAgentAt(t, pluginDir, a.realHome, "")
		if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1-in-wal", "v2-from-A"}) {
			t.Fatalf("DB rows after WAL-removal resume = %v, want [v1-in-wal v2-from-A]", got)
		}
	})
}

// Regression test: uninspectable/legacy holder fails closed in dropRuntime and
// AccountDelete without touching credentials or removing the account directory.
func TestAccountDeleteFailsClosedOnUninspectableHolder(t *testing.T) {
	pluginDir, realHome, holdsDir := t.TempDir(), t.TempDir(), t.TempDir()
	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, holdsDir)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")

	sum := sha256.Sum256([]byte(a.holdKey(idA)))
	sock := filepath.Join(holdsDir, hex.EncodeToString(sum[:8]))
	if err := os.WriteFile(sock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.dropRuntime(t.Context(), idA); err == nil {
		t.Fatal("dropRuntime succeeded despite uninspectable legacy holder")
	}
	if err := a.AccountDelete(t.Context(), idA); !errors.Is(err, errAccountBusy) {
		t.Fatalf("AccountDelete with legacy holder = %v, want errAccountBusy", err)
	}
	if _, err := os.Stat(filepath.Join(cliA, oauthTokenFile)); err != nil {
		t.Fatalf("token removed despite busy rejection: %v", err)
	}
}

// Regression test: if a message is appended into target's WAL right after the
// target SQLite snapshot completes (before post-snapshot sidecar checks), the
// transfer must reject as active/changed and keep the WAL message intact.
func TestAccountTransferRejectsWALWriteDuringTargetSnapshot(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "wal-write-during-snapshot"
	seedTranscript(t, pluginDir, native, "")
	defDB := filepath.Join(defaultCLI, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(defDB), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: defDB, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	liveDef, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = liveDef.Close() }()
	if _, err := liveDef.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v1-in-wal')`); err != nil {
		t.Fatal(err)
	}

	mustCompleteTransfer(t, a, native, "", idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

	a.onAfterDBCopy = func(_ string, target bool) error {
		if !target {
			return nil
		}
		_, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v2-concurrent-wal')`)
		return err
	}
	err = a.AccountTransfer(t.Context(), native, idA, "")
	a.onAfterDBCopy = nil
	if err == nil || !strings.Contains(err.Error(), "changed during transfer") {
		t.Fatalf("AccountTransfer with concurrent WAL write = %v, want changed-during-transfer rejection", err)
	}
	if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1-in-wal", "v2-concurrent-wal"}) {
		t.Fatalf("concurrent WAL message lost: %v", got)
	}
}

// Regression test: if the first brain file (or DB WAL) is modified after the
// whole-batch pre-check passes, the just-in-time re-check before mutation must
// stop with conflict, preserve both target and staged copies, and yield the
// same conflict on restart recovery.
func TestAccountTransferRejectsEditAfterPrecheck(t *testing.T) {
	t.Run("first_brain_file_edited_after_precheck", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "brain-edit-after-precheck"
		seedTranscript(t, pluginDir, native, "")
		seedSessionSQLite(t, filepath.Join(defaultCLI, "conversations", native+".db"), []string{"v1"}, false)
		firstDef := filepath.Join(defaultCLI, "brain", native, "a-first.md")
		secondDef := filepath.Join(defaultCLI, "brain", native, "b-second.md")
		if err := os.MkdirAll(filepath.Dir(firstDef), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(firstDef, []byte("v1-a"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(secondDef, []byte("v1-b"), 0o600); err != nil {
			t.Fatal(err)
		}

		mustCompleteTransfer(t, a, native, "", idA)

		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)
		if err := os.WriteFile(filepath.Join(cliA, "brain", native, "a-first.md"), []byte("v2-a"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(cliA, "brain", native, "b-second.md"), []byte("v2-b"), 0o600); err != nil {
			t.Fatal(err)
		}

		a.onAfterPrecheck = func(string) error {
			return os.WriteFile(firstDef, []byte("v3-user-edit"), 0o600)
		}
		err := a.AccountTransfer(t.Context(), native, idA, "")
		a.onAfterPrecheck = nil
		if err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("AccountTransfer after post-precheck edit = %v, want conflict", err)
		}
		if b, rerr := os.ReadFile(firstDef); rerr != nil || string(b) != "v3-user-edit" {
			t.Fatalf("user edit overwritten: %q, %v", b, rerr)
		}
		if b, rerr := os.ReadFile(secondDef); rerr != nil || string(b) != "v1-b" {
			t.Fatalf("subsequent brain file overwritten after conflict: %q, %v", b, rerr)
		}
		rec, ok, rerr := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
		if rerr != nil || !ok || rec.Active == nil {
			t.Fatalf("expected active record preserved: %+v, %v", rec, rerr)
		}
		stagedFirst := filepath.Join(defaultCLI, rec.Active.StageDir, "brain", native, "a-first.md")
		if b, rerr := os.ReadFile(stagedFirst); rerr != nil || string(b) != "v2-a" {
			t.Fatalf("staged copy not preserved: %q, %v", b, rerr)
		}

		// Restart recovery must reach the same conflict conclusion and keep both copies.
		a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
		if err := a2.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("post-restart recovery = %v, want conflict", err)
		}
		if b, rerr := os.ReadFile(firstDef); rerr != nil || string(b) != "v3-user-edit" {
			t.Fatalf("user edit lost on restart: %q, %v", b, rerr)
		}
		if b, rerr := os.ReadFile(stagedFirst); rerr != nil || string(b) != "v2-a" {
			t.Fatalf("staged copy lost on restart: %q, %v", b, rerr)
		}
	})

	t.Run("db_wal_written_after_precheck_preserves_main_db", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "wal-edit-after-precheck"
		seedTranscript(t, pluginDir, native, "")
		defDB := filepath.Join(defaultCLI, "conversations", native+".db")
		seedSessionSQLite(t, defDB, []string{"v1"}, false)

		mustCompleteTransfer(t, a, native, "", idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

		var liveDef *sql.DB
		defer func() {
			if liveDef != nil {
				_ = liveDef.Close()
			}
		}()
		a.onAfterPrecheck = func(string) error {
			u := url.URL{Scheme: "file", Path: defDB, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
			var err error
			liveDef, err = sql.Open("sqlite", u.String())
			if err != nil {
				return err
			}
			_, err = liveDef.Exec(`INSERT INTO messages(body) VALUES ('v2-after-precheck-wal')`)
			return err
		}
		err := a.AccountTransfer(t.Context(), native, idA, "")
		a.onAfterPrecheck = nil
		if err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("AccountTransfer after post-precheck WAL write = %v, want conflict", err)
		}
		if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1", "v2-after-precheck-wal"}) {
			t.Fatalf("target DB overwritten despite post-precheck WAL write: %v", got)
		}
	})
}

// Regression test: if another connection commits and checkpoints the source DB
// while source DB files are being copied, transfer must refuse.
func TestAccountTransferRejectsSourceCommitAndCheckpointDuringCopy(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
	native := "src-checkpoint-during-copy"
	seedTranscript(t, pluginDir, native, idA)

	dbA := filepath.Join(cliA, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(dbA), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: dbA, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	liveA, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	defer func() {
		if !closed {
			_ = liveA.Close()
		}
	}()
	if _, err := liveA.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := liveA.Exec(`INSERT INTO messages(body) VALUES ('v1-in-wal')`); err != nil {
		t.Fatal(err)
	}

	a.onAfterDBCopy = func(_ string, target bool) error {
		if target {
			return nil
		}
		if _, err := liveA.Exec(`INSERT INTO messages(body) VALUES ('v2-committed')`); err != nil {
			return err
		}
		if _, err := liveA.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return err
		}
		closed = true
		return liveA.Close()
	}
	err = a.AccountTransfer(t.Context(), native, idA, idB)
	a.onAfterDBCopy = nil
	if err == nil || !strings.Contains(err.Error(), "changed during transfer") {
		t.Fatalf("AccountTransfer with concurrent source commit+checkpoint = %v, want changed-during-transfer rejection", err)
	}
	if _, statErr := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("target DB should not exist after rejected copy: %v", statErr)
	}
	if got := readSessionSQLiteRows(t, dbA); !slices.Equal(got, []string{"v1-in-wal", "v2-committed"}) {
		t.Fatalf("source DB rows = %v, want [v1-in-wal v2-committed]", got)
	}
}

// Regression test: presence of a SQLite rollback journal (-journal) on source
// or target refuses the transfer without modifying either side.
func TestAccountTransferRejectsRollbackJournalOnSourceOrTarget(t *testing.T) {
	t.Run("source_journal", func(t *testing.T) {
		a, pluginDir, _ := newTransferTestAgent(t)
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "src-journal-reject"
		seedTranscript(t, pluginDir, native, idA)
		dbA := filepath.Join(cliA, "conversations", native+".db")
		seedSessionSQLite(t, dbA, []string{"v1"}, false)
		journalA := dbA + "-journal"
		if err := os.WriteFile(journalA, []byte("rollback-journal"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil || !strings.Contains(err.Error(), "rollback journal") {
			t.Fatalf("AccountTransfer with source -journal = %v, want rollback journal refusal", err)
		}
		if b, err := os.ReadFile(journalA); err != nil || string(b) != "rollback-journal" {
			t.Fatalf("source -journal modified: %q, %v", b, err)
		}
		if _, err := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target DB created despite source -journal: %v", err)
		}
	})

	t.Run("target_journal", func(t *testing.T) {
		a, pluginDir, _ := newTransferTestAgent(t)
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "dst-journal-reject"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)
		mustCompleteTransfer(t, a, native, idA, idB)
		mustCompleteTransfer(t, a, native, idB, idA)

		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
		dbB := filepath.Join(cliB, "conversations", native+".db")
		dbBBefore, err := os.ReadFile(dbB)
		if err != nil {
			t.Fatal(err)
		}
		journalB := dbB + "-journal"
		if err := os.WriteFile(journalB, []byte("target-journal"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil || !strings.Contains(err.Error(), "rollback journal") {
			t.Fatalf("AccountTransfer with target -journal = %v, want rollback journal refusal", err)
		}
		if b, err := os.ReadFile(journalB); err != nil || string(b) != "target-journal" {
			t.Fatalf("target -journal modified: %q, %v", b, err)
		}
		if dbBAfter, err := os.ReadFile(dbB); err != nil || !slices.Equal(dbBAfter, dbBBefore) {
			t.Fatalf("target DB modified despite target -journal: err=%v", err)
		}
		if got := readSessionSQLiteRows(t, filepath.Join(cliA, "conversations", native+".db")); !slices.Equal(got, []string{"v1", "v2"}) {
			t.Fatalf("source DB modified despite target -journal: %v", got)
		}
	})
}

// Regression test: during DB-group re-check, hashing the main DB happens before
// checking -shm and -wal, so a WAL-only append landing during the DB hash is
// caught as a conflict without touching the target DB.
func TestAccountTransferRejectsWALAppendDuringDBGroupRecheck(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "wal-append-during-db-recheck"
	seedTranscript(t, pluginDir, native, "")
	defDB := filepath.Join(defaultCLI, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(defDB), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: defDB, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)"}
	liveDef, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = liveDef.Close() }()
	if _, err := liveDef.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v1-in-wal')`); err != nil {
		t.Fatal(err)
	}

	mustCompleteTransfer(t, a, native, "", idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

	var checkedOrder []string
	a.onAfterDBGroupCheckFile = func(rel string) error {
		checkedOrder = append(checkedOrder, filepath.Base(rel))
		if strings.HasSuffix(rel, ".db") {
			_, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v2-wal-during-recheck')`)
			return err
		}
		return nil
	}
	err = a.AccountTransfer(t.Context(), native, idA, "")
	a.onAfterDBGroupCheckFile = nil
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("AccountTransfer with WAL append during DB recheck = %v, want conflict", err)
	}
	if len(checkedOrder) < 1 || checkedOrder[0] != native+".db" {
		t.Fatalf("DB group re-check order = %v, want %s first", checkedOrder, native+".db")
	}
	if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1-in-wal", "v2-wal-during-recheck"}) {
		t.Fatalf("target DB overwritten or WAL message lost: %v", got)
	}
}

// Regression test: transferring a WAL-mode database that has no -wal/-shm files
// must never create new sidecar files in the source or target live directories.
func TestAccountTransferWALModeDBWithoutWALLeavesNoNewSidecars(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
	native := "wal-mode-no-sidecars"
	seedTranscript(t, pluginDir, native, idA)

	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)
	convNames := func(cliDir string) []string {
		entries, err := os.ReadDir(filepath.Join(cliDir, "conversations"))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		slices.Sort(names)
		return names
	}
	wantOnly := []string{native + ".db"}
	if got := convNames(cliA); !slices.Equal(got, wantOnly) {
		t.Fatalf("initial cliA conversations = %v, want %v", got, wantOnly)
	}

	mustCompleteTransfer(t, a, native, idA, idB)
	if got := convNames(cliA); !slices.Equal(got, wantOnly) {
		t.Fatalf("cliA gained sidecars after A->B: %v", got)
	}
	if got := convNames(cliB); !slices.Equal(got, wantOnly) {
		t.Fatalf("cliB gained sidecars after A->B: %v", got)
	}

	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"v2"}, false)
	mustCompleteTransfer(t, a, native, idB, idA)
	if got := convNames(cliA); !slices.Equal(got, wantOnly) {
		t.Fatalf("cliA gained sidecars after B->A: %v", got)
	}
	if got := convNames(cliB); !slices.Equal(got, wantOnly) {
		t.Fatalf("cliB gained sidecars after B->A: %v", got)
	}
}

// Regression test: an item skipped during Pass 1 (already matching AfterHash)
// must be re-confirmed before committing the new target snapshot.
func TestAccountTransferRechecksSkippedItemBeforeCommit(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA, idB := uri.NewID().String(), uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
	native := "skipped-recheck-before-commit"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)
	noteA := filepath.Join(cliA, "brain", native, "note.md")
	if err := os.MkdirAll(filepath.Dir(noteA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noteA, []byte("same-note"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustCompleteTransfer(t, a, native, idA, idB)
	mustCompleteTransfer(t, a, native, idB, idA)

	// Advance only the DB on A; note.md is identical on A and B so Pass 1 skips note.md.
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
	noteB := filepath.Join(cliB, "brain", native, "note.md")
	a.onAfterInstallFile = func(rel string) error {
		if strings.HasSuffix(rel, ".db") {
			return os.WriteFile(noteB, []byte("user-edit-during-install"), 0o600)
		}
		return nil
	}
	err := a.AccountTransfer(t.Context(), native, idA, idB)
	a.onAfterInstallFile = nil
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("AccountTransfer when Pass-1 skipped file changed before commit = %v, want conflict", err)
	}
	if b, rerr := os.ReadFile(noteB); rerr != nil || string(b) != "user-edit-during-install" {
		t.Fatalf("noteB overwritten: %q, %v", b, rerr)
	}
}

// Regression test: if a target rollback journal (.db-journal) appears after
// statePrepared is persisted (or after pre-check), recovery and install must
// stop with conflict and preserve target DB, -journal, and staged copy intact.
func TestAccountTransferRejectsJournalAppearingAfterPrepared(t *testing.T) {
	t.Run("recovery_after_prepared_with_journal", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "journal-after-prepared"
		seedTranscript(t, pluginDir, native, "")
		defDB := filepath.Join(defaultCLI, "conversations", native+".db")
		seedSessionSQLite(t, defDB, []string{"v1"}, false)
		mustCompleteTransfer(t, a, native, "", idA)

		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)
		a.onTransferPhase = func(phase, _ string) error {
			if phase == string(statePrepared) {
				return errors.New("stop at prepared")
			}
			return nil
		}
		if err := a.AccountTransfer(t.Context(), native, idA, ""); err == nil {
			t.Fatal("expected stop at prepared")
		}
		a.onTransferPhase = nil

		dbBefore, err := os.ReadFile(defDB)
		if err != nil {
			t.Fatal(err)
		}
		journalPath := defDB + "-journal"
		if err := os.WriteFile(journalPath, []byte("late-rollback-journal"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Recovery must stop with conflict, leave target DB and -journal intact, and keep stage.
		a2, _ := newTransferTestAgentAt(t, pluginDir, a.realHome, "")
		if err := a2.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("recovery with late -journal = %v, want conflict", err)
		}
		if dbAfter, err := os.ReadFile(defDB); err != nil || !slices.Equal(dbAfter, dbBefore) {
			t.Fatalf("target DB modified despite late -journal: err=%v", err)
		}
		if b, err := os.ReadFile(journalPath); err != nil || string(b) != "late-rollback-journal" {
			t.Fatalf("target -journal deleted or modified: %q, %v", b, err)
		}
		rec, ok, rerr := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
		if rerr != nil || !ok || rec.Active == nil {
			t.Fatalf("expected active record preserved: %+v, %v", rec, rerr)
		}
		stagedDB := filepath.Join(defaultCLI, rec.Active.StageDir, "conversations", native+".db")
		if got := readSessionSQLiteRows(t, stagedDB); !slices.Equal(got, []string{"v1", "v2-from-A"}) {
			t.Fatalf("staged DB not preserved: %v", got)
		}
	})

	t.Run("install_journal_appears_after_precheck", func(t *testing.T) {
		a, pluginDir, defaultCLI := newTransferTestAgent(t)
		idA := uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		native := "journal-after-precheck"
		seedTranscript(t, pluginDir, native, "")
		defDB := filepath.Join(defaultCLI, "conversations", native+".db")
		seedSessionSQLite(t, defDB, []string{"v1"}, false)
		mustCompleteTransfer(t, a, native, "", idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

		dbBefore, err := os.ReadFile(defDB)
		if err != nil {
			t.Fatal(err)
		}
		journalPath := defDB + "-journal"
		a.onAfterPrecheck = func(string) error {
			return os.WriteFile(journalPath, []byte("post-precheck-journal"), 0o600)
		}
		err = a.AccountTransfer(t.Context(), native, idA, "")
		a.onAfterPrecheck = nil
		if err == nil || !strings.Contains(err.Error(), "conflict") {
			t.Fatalf("AccountTransfer with post-precheck -journal = %v, want conflict", err)
		}
		if dbAfter, err := os.ReadFile(defDB); err != nil || !slices.Equal(dbAfter, dbBefore) {
			t.Fatalf("target DB modified despite post-precheck -journal: err=%v", err)
		}
		if b, err := os.ReadFile(journalPath); err != nil || string(b) != "post-precheck-journal" {
			t.Fatalf("target -journal deleted or modified: %q, %v", b, err)
		}
	})
}

// Regression test: while streaming a large checkpointed -wal file during
// DB-group re-check, a live SQLite writer with journal_size_limit=-1 and
// wal_autocheckpoint=0 commits a small message by reusing -wal from offset 0.
// The lightweight sidecar stamp re-check must catch it and preserve both copies.
func TestAccountTransferRejectsWALReuseDuringLargeWALRead(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "wal-reuse-during-read"
	seedTranscript(t, pluginDir, native, "")
	defDB := filepath.Join(defaultCLI, "conversations", native+".db")
	if err := os.MkdirAll(filepath.Dir(defDB), 0o700); err != nil {
		t.Fatal(err)
	}
	u := url.URL{Scheme: "file", Path: defDB, RawQuery: "_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)&_pragma=journal_size_limit(-1)"}
	liveDef, err := sql.Open("sqlite", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = liveDef.Close() }()
	if _, err := liveDef.Exec(`CREATE TABLE messages (id INTEGER PRIMARY KEY AUTOINCREMENT, body TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	// Populate > 3 MiB into -wal, then run wal_checkpoint(FULL) while keeping
	// the connection open so the next commit reuses -wal from offset 0.
	tx, err := liveDef.Begin()
	if err != nil {
		t.Fatal(err)
	}
	pad := strings.Repeat("w", 4096)
	for range 800 {
		if _, err := tx.Exec(`INSERT INTO messages(body) VALUES (?)`, pad); err != nil {
			_ = tx.Rollback()
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if _, err := liveDef.Exec(`PRAGMA wal_checkpoint(FULL)`); err != nil {
		t.Fatal(err)
	}
	walFI, err := os.Stat(defDB + "-wal")
	if err != nil || walFI.Size() < 2<<20 {
		t.Fatalf("expected large retained -wal (>=2 MiB), got fi=%v err=%v", walFI, err)
	}

	mustCompleteTransfer(t, a, native, "", idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

	injected := false
	a.onWALHashRead = func(readBytes int64) error {
		if injected || readBytes < 2<<20 {
			return nil
		}
		injected = true
		_, err := liveDef.Exec(`INSERT INTO messages(body) VALUES ('v2-reused-wal-head')`)
		return err
	}
	err = a.AccountTransfer(t.Context(), native, idA, "")
	a.onWALHashRead = nil
	if !injected {
		t.Fatal("onWALHashRead hook did not fire after 2 MiB")
	}
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("AccountTransfer during WAL head reuse = %v, want conflict", err)
	}
	rows := readSessionSQLiteRows(t, defDB)
	if len(rows) == 0 || rows[len(rows)-1] != "v2-reused-wal-head" {
		t.Fatalf("reused WAL message lost; last row = %q (count=%d)", rows[max(0, len(rows)-1)], len(rows))
	}
	rec, ok, rerr := readTransferRecord(filepath.Join(pluginDir, transfersDirName, native+".json"))
	if rerr != nil || !ok || rec.Active == nil {
		t.Fatalf("expected active record preserved: %+v, %v", rec, rerr)
	}
	stagedDB := filepath.Join(defaultCLI, rec.Active.StageDir, "conversations", native+".db")
	stagedRows := readSessionSQLiteRows(t, stagedDB)
	if len(stagedRows) == 0 || stagedRows[len(stagedRows)-1] != "v2-from-A" {
		t.Fatalf("staged DB not preserved; last row = %q", stagedRows[max(0, len(stagedRows)-1)])
	}
}

// Verify full DB-group re-check order (.db, -shm, -wal) with no concurrent write.
func TestAccountTransferDBGroupRecheckOrderWithoutConcurrentWrite(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "db-group-order-clean"
	seedTranscript(t, pluginDir, native, "")
	defDB := filepath.Join(defaultCLI, "conversations", native+".db")
	seedSessionSQLite(t, defDB, []string{"v1"}, false)
	mustCompleteTransfer(t, a, native, "", idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2-from-A"}, false)

	var checkedOrder []string
	a.onAfterDBGroupCheckFile = func(rel string) error {
		checkedOrder = append(checkedOrder, filepath.Base(rel))
		return nil
	}
	mustCompleteTransfer(t, a, native, idA, "")
	a.onAfterDBGroupCheckFile = nil

	want := []string{native + ".db", native + ".db-shm", native + ".db-wal"}
	if !slices.Equal(checkedOrder, want) {
		t.Fatalf("DB group re-check order = %v, want %v", checkedOrder, want)
	}
	if got := readSessionSQLiteRows(t, defDB); !slices.Equal(got, []string{"v1", "v2-from-A"}) {
		t.Fatalf("target DB rows = %v, want [v1 v2-from-A]", got)
	}
}

func TestACPUsageMeterAttributesThroughAccount(t *testing.T) {
	a, _, _ := newTransferTestAgent(t)
	m := a.Meter()
	lineA := []byte(`{"id":"u1","at":1700000000000,"account":"acct-a","kind":"stop","model":"m","cwd":"/tmp","stop":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":5}}}`)
	lineB := []byte(`{"id":"u2","at":1700000001000,"account":"acct-b","kind":"stop","model":"m","cwd":"/tmp","stop":{"stopReason":"end_turn","usage":{"inputTokens":20,"outputTokens":7}}}`)
	lineDef := []byte(`{"id":"u3","at":1700000002000,"kind":"stop","model":"m","cwd":"/tmp","stop":{"stopReason":"end_turn","usage":{"inputTokens":30,"outputTokens":9}}}`)

	if u := m.Line(lineA); len(u) != 1 || u[0].Through != "acct-a" {
		t.Fatalf("lineA Through = %+v", u)
	}
	if u := m.Line(lineB); len(u) != 1 || u[0].Through != "acct-b" {
		t.Fatalf("lineB Through = %+v", u)
	}
	if u := m.Line(lineDef); len(u) != 1 || u[0].Through != "" {
		t.Fatalf("lineDef Through = %+v", u)
	}
	_ = app.Usage{}
}
