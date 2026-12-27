//go:build linux || darwin

package agyacp

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"path/filepath"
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
	// Disable auto-checkpoint so rows stay in the -wal file when keepWAL is true.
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
		// Copy the live -wal while db is open, then close without truncating
		// or keep connection open as needed by caller.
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
	line := `{"id":"1","kind":"user","text":"hello"}` + "\n"
	if accountID != "" {
		line = `{"id":"1","account":"` + accountID + `","kind":"user","text":"hello"}` + "\n"
	}
	if err := os.WriteFile(tr, []byte(line), 0o600); err != nil {
		t.Fatal(err)
	}
}

func newTransferTestAgent(t *testing.T) (*Agent, string, string) {
	t.Helper()
	pluginDir := t.TempDir()
	realHome := t.TempDir()
	defaultCLI := filepath.Join(realHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(defaultCLI, 0o700); err != nil {
		t.Fatal(err)
	}
	a, err := New(t.Context(), Config{
		Path: "/nonexistent/agy",
		Dir:  pluginDir,
		Home: defaultCLI,
		Env:  []string{"HOME=" + realHome},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a, pluginDir, defaultCLI
}

func prepareSignedInAccount(t *testing.T, pluginDir, id, email string) string {
	t.Helper()
	home := filepath.Join(pluginDir, "accounts", id, "home")
	writeSyntheticToken(t, home, email, "tok-"+id)
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func TestAccountTransferWhitelistSQLiteWALAndPermissions(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "11111111-2222-3333-4444-555555555555"
	seedTranscript(t, pluginDir, native, idA)

	// Open WAL DB and keep an open reader/writer with uncheckpointed WAL frames
	// (no write lock held) to verify read-only VACUUM INTO captures WAL rows.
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

	// Add brain files, annotations, and decoy files that MUST NOT be copied.
	brainFileA := filepath.Join(cliA, "brain", native, "sub", "plan.md")
	if err := os.MkdirAll(filepath.Dir(brainFileA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(brainFileA, []byte("# Plan\nstep 1"), 0o600); err != nil {
		t.Fatal(err)
	}
	annA := filepath.Join(cliA, "annotations", native+".pbtxt")
	if err := os.MkdirAll(filepath.Dir(annA), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(annA, []byte("note: \"ok\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Decoys in A: settings, summary index, another conversation.
	if err := os.WriteFile(filepath.Join(cliA, "settings.json"), []byte(`{"from":"A"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliA, "conversation_summaries.db"), []byte("summary-A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliA, "conversations", "other.db"), []byte("other-session"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Distinct settings in B that must remain untouched.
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

	// Verify target DB has all WAL rows, mode 0600, no leaked -wal/-shm.
	dbB := filepath.Join(cliB, "conversations", native+".db")
	gotRows := readSessionSQLiteRows(t, dbB)
	if len(gotRows) != 2 || gotRows[0] != "turn-1-base" || gotRows[1] != "turn-2-wal" {
		t.Fatalf("target DB rows = %v, want [turn-1-base turn-2-wal]", gotRows)
	}
	fi, err := os.Lstat(dbB)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("target DB perm = %v, err = %v, want 0600", fi.Mode().Perm(), err)
	}
	brainFileB := filepath.Join(cliB, "brain", native, "sub", "plan.md")
	bdata, err := os.ReadFile(brainFileB)
	if err != nil || string(bdata) != "# Plan\nstep 1" {
		t.Fatalf("target brain file = %q, %v", bdata, err)
	}
	if bfi, err := os.Lstat(brainFileB); err != nil || bfi.Mode().Perm() != 0o600 {
		t.Fatalf("target brain file perm = %v, err = %v", bfi.Mode().Perm(), err)
	}
	if dfi, err := os.Lstat(filepath.Dir(brainFileB)); err != nil || dfi.Mode().Perm() != 0o700 {
		t.Fatalf("target brain dir perm = %v, err = %v", dfi.Mode().Perm(), err)
	}
	adata, err := os.ReadFile(filepath.Join(cliB, "annotations", native+".pbtxt"))
	if err != nil || string(adata) != "note: \"ok\"\n" {
		t.Fatalf("target annotations = %q, %v", adata, err)
	}

	// Decoys and credentials in B untouched; other.db and summary not copied.
	if b, err := os.ReadFile(filepath.Join(cliB, "settings.json")); err != nil || string(b) != `{"from":"B"}` {
		t.Fatalf("target settings overwritten: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(cliB, oauthTokenFile)); err != nil || string(b) != string(tokBBefore) {
		t.Fatalf("target token overwritten")
	}
	if _, err := os.Lstat(filepath.Join(cliB, "conversation_summaries.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("conversation_summaries.db was copied to target")
	}
	if _, err := os.Lstat(filepath.Join(cliB, "conversations", "other.db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("other.db was copied to target")
	}
	// Source files still intact.
	if _, err := os.Lstat(dbA); err != nil {
		t.Fatalf("source DB missing after transfer: %v", err)
	}
	if b, err := os.ReadFile(brainFileA); err != nil || string(b) != "# Plan\nstep 1" {
		t.Fatalf("source brain modified: %q, %v", b, err)
	}

	// Ownership before finish: both A (owner) and B (pending) are authorized; C is refused.
	idC := uri.NewID().String()
	if ok, settle := a.checkSessionOwner(native, idA); !ok || !settle {
		t.Fatalf("before finish: A owner=(%v,%v), want (true,true)", ok, settle)
	}
	if ok, settle := a.checkSessionOwner(native, idB); !ok || !settle {
		t.Fatalf("before finish: B pending=(%v,%v), want (true,true)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idC); ok {
		t.Fatal("unrelated account C was authorized")
	}

	// Finalize commit -> B is sole owner, A is no longer authorized.
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatalf("AccountTransferFinish: %v", err)
	}
	if ok, settle := a.checkSessionOwner(native, idB); !ok || settle {
		t.Fatalf("after commit: B=(%v,%v), want (true,false)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idA); ok {
		t.Fatal("after commit: old account A remained authorized")
	}
}

func TestAccountTransferWALWithoutSHMFallback(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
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
	// Snapshot raw .db and .db-wal before closing (closing checkpoints WAL),
	// then write them back without -shm to simulate an uncheckpointed WAL after crash.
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

	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("AccountTransfer WAL-without-SHM: %v", err)
	}
	got := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db"))
	if len(got) != 1 || got[0] != "wal-frame-only" {
		t.Fatalf("got rows = %v, want [wal-frame-only]", got)
	}
	// Source must remain unmodified (no -shm created in source).
	if _, err := os.Lstat(dbA + "-shm"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("transfer mutated source by creating -shm: %v", err)
	}
}

func TestAccountTransferRejectsSymlinksAndBadNativeIDs(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	_ = prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	for _, bad := range []string{"", "../escape", "a/b", ".hidden", "has space"} {
		if err := a.AccountTransfer(t.Context(), bad, idA, idB); err == nil {
			t.Errorf("accepted invalid native id %q", bad)
		}
	}

	// Symlink inside brain/<native>/ must be rejected.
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

	// Symlink for conversations/<native>.db must be rejected.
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
	idA := uri.NewID().String()
	idB := uri.NewID().String()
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

	// 1. A -> B succeeds and commits.
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("A->B: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatalf("A->B finish: %v", err)
	}

	// 2. B adds turn 2, adds a new brain file, and removes fromA.md.
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"t2-on-B"}, false)
	if err := os.WriteFile(filepath.Join(cliB, "brain", native, "fromB.md"), []byte("artifact-B"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(cliB, "brain", native, "fromA.md"))

	// 3. B -> A succeeds because A's files match its recorded snapshot; A gets
	// B's newer DB and fromB.md AND retains unmodified fromA.md (no content lost).
	if err := a.AccountTransfer(t.Context(), native, idB, idA); err != nil {
		t.Fatalf("B->A: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idB, idA, true); err != nil {
		t.Fatalf("B->A finish: %v", err)
	}
	gotRows := readSessionSQLiteRows(t, filepath.Join(cliA, "conversations", native+".db"))
	if len(gotRows) != 2 || gotRows[1] != "t2-on-B" {
		t.Fatalf("A rows after B->A = %v, want [t1-on-A t2-on-B]", gotRows)
	}
	if b, err := os.ReadFile(filepath.Join(cliA, "brain", native, "fromB.md")); err != nil || string(b) != "artifact-B" {
		t.Fatalf("A missing fromB.md: %q, %v", b, err)
	}
	if b, err := os.ReadFile(filepath.Join(cliA, "brain", native, "fromA.md")); err != nil || string(b) != "artifact-A" {
		t.Fatalf("A lost unmodified fromA.md: %q, %v", b, err)
	}

	// 4. If B is modified out-of-band (diverged from recorded snapshot), A -> B MUST REFUSE.
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"rogue-on-B"}, false)
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("expected conflict refusal on diverged target, got %v", err)
	}

	// 5. Untracked conflicting files on target (no transfer record) MUST REFUSE.
	native2 := "untracked-conflict"
	seedTranscript(t, pluginDir, native2, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native2+".db"), []string{"source-data"}, false)
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native2+".db"), []string{"different-target-data"}, false)
	if err := a.AccountTransfer(t.Context(), native2, idA, idB); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("expected conflicting refusal, got %v", err)
	}
}

func TestAccountTransferCrashPointsAndRecovery(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "crash-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

	// Crash 1: failure during staging leaves target clean and A as owner.
	a.onBeforeTransferStage = func(string, string, string) error { return errors.New("simulated ENOSPC") }
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil {
		t.Fatal("expected staging failure")
	}
	a.onBeforeTransferStage = nil
	if _, err := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("target DB created despite staging failure")
	}
	if ok, _ := a.checkSessionOwner(native, idA); !ok {
		t.Fatal("A lost ownership after staging failure")
	}

	// Establish initial valid transfer A -> B -> A so B has existing v1 files.
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransfer(t.Context(), native, idB, idA); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idB, idA, true); err != nil {
		t.Fatal(err)
	}
	// Advance A to v2.
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)

	// Crash 2: failure mid-swap rolls B back cleanly to v1.
	a.onMidTransferSwap = func(string) error { return errors.New("simulated mid-swap crash") }
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil {
		t.Fatal("expected mid-swap failure")
	}
	a.onMidTransferSwap = nil
	if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 1 || rows[0] != "v1" {
		t.Fatalf("target B not rolled back cleanly: %v", rows)
	}

	// Crash 3: simulated SIGKILL leaving .transfer-backup-* and .transfer-* dirs.
	backConv := filepath.Join(cliB, transferBackPrefix+"crash-deadbeef", "conversations")
	if err := os.MkdirAll(backConv, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(cliB, "conversations", native+".db"), filepath.Join(backConv, native+".db")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(cliB, transferStagePrefix+"crash-deadbeef"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := recoverTransfers(cliB); err != nil {
		t.Fatalf("recoverTransfers: %v", err)
	}
	if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 1 || rows[0] != "v1" {
		t.Fatalf("recoverTransfers did not restore backup: %v", rows)
	}

	// Crash 4: crash between Phase 2 and Phase 3 (BoltDB stayed on A).
	// A still owns session, settles pending on next turn, and retry A -> B succeeds!
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("A->B before simulated crash: %v", err)
	}
	a.settlePendingOwnership(t.Context(), native, idA)
	if ok, settle := a.checkSessionOwner(native, idA); !ok || settle {
		t.Fatalf("A after crash settle = (%v,%v), want (true,false)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idB); ok {
		t.Fatal("B remained authorized after A won post-crash")
	}
	// Advance A to v3 and retry A -> B: B matches recorded accounts[B], so retry succeeds!
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v3"}, false)
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("retry A->B after crash: %v", err)
	}
	// Crash 5: crash between Phase 3 and Phase 4 (BoltDB committed B).
	// B is authorized via pending and settles ownership on next turn!
	if ok, settle := a.checkSessionOwner(native, idB); !ok || !settle {
		t.Fatalf("B before settle = (%v,%v), want (true,true)", ok, settle)
	}
	a.settlePendingOwnership(t.Context(), native, idB)
	if ok, settle := a.checkSessionOwner(native, idB); !ok || settle {
		t.Fatalf("B after settle = (%v,%v), want (true,false)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idA); ok {
		t.Fatal("A remained authorized after B settled ownership")
	}
}

func TestAccountTransferConcurrentLockingNoDeadlockAndSignedOutRejection(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	// Concurrent A->B on s1 and B->A on s2 must never deadlock.
	s1, s2 := "concurrent-s1", "concurrent-s2"
	seedTranscript(t, pluginDir, s1, idA)
	seedTranscript(t, pluginDir, s2, idB)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s1+".db"), []string{"s1"}, false)
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", s2+".db"), []string{"s2"}, false)

	var wg sync.WaitGroup
	errs := make([]error, 2)
	wg.Add(2)
	go func() {
		defer wg.Done()
		errs[0] = a.AccountTransfer(t.Context(), s1, idA, idB)
	}()
	go func() {
		defer wg.Done()
		errs[1] = a.AccountTransfer(t.Context(), s2, idB, idA)
	}()
	wg.Wait()
	if errs[0] != nil || errs[1] != nil {
		t.Fatalf("concurrent transfers failed: %v, %v", errs[0], errs[1])
	}

	// Default account ("") <-> added account transfer works.
	sDef := "default-session"
	seedTranscript(t, pluginDir, sDef, "")
	seedSessionSQLite(t, filepath.Join(defaultCLI, "conversations", sDef+".db"), []string{"from-default"}, false)
	if err := a.AccountTransfer(t.Context(), sDef, "", idA); err != nil {
		t.Fatalf("default->A transfer: %v", err)
	}
	if rows := readSessionSQLiteRows(t, filepath.Join(cliA, "conversations", sDef+".db")); len(rows) != 1 || rows[0] != "from-default" {
		t.Fatalf("default->A rows = %v", rows)
	}

	// Exclusive lock held on target account (e.g. sign-in or delete) causes bounded timeout.
	sBusy := "busy-lock-session"
	seedTranscript(t, pluginDir, sBusy, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", sBusy+".db"), []string{"busy"}, false)
	exLock, err := tryAccountLock(filepath.Join(pluginDir, "accounts", idB), syscall.LOCK_EX)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = exLock.Close() }()
	start := time.Now()
	shortCtx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	if err := a.AccountTransfer(shortCtx, sBusy, idA, idB); err == nil {
		t.Fatal("transfer succeeded while target held LOCK_EX")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("transfer waited too long on locked account: %v", time.Since(start))
	}

	// Target account without token file (signed out) is rejected.
	idSignedOut := uri.NewID().String()
	if _, err := ensureDirChain(pluginDir, "accounts", idSignedOut, "home", ".gemini", "antigravity-cli"); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransfer(t.Context(), sBusy, idA, idSignedOut); err == nil || !strings.Contains(err.Error(), "not signed in") {
		t.Fatalf("expected signed-out refusal, got %v", err)
	}
}

func TestACPUsageMeterAttributesThroughAccount(t *testing.T) {
	a, _, _ := newTransferTestAgent(t)
	m := a.Meter()
	lineA := []byte(`{"id":"u1","at":1700000000000,"account":"acct-a","kind":"stop","model":"gemini-2.5-pro","cwd":"/tmp","stop":{"stopReason":"end_turn","usage":{"inputTokens":10,"outputTokens":5}}}`)
	lineB := []byte(`{"id":"u2","at":1700000001000,"account":"acct-b","kind":"stop","model":"gemini-2.5-pro","cwd":"/tmp","stop":{"stopReason":"end_turn","usage":{"inputTokens":20,"outputTokens":7}}}`)
	lineDef := []byte(`{"id":"u3","at":1700000002000,"kind":"stop","model":"gemini-2.5-pro","cwd":"/tmp","stop":{"stopReason":"end_turn","usage":{"inputTokens":30,"outputTokens":9}}}`)

	uA := m.Line(lineA)
	uB := m.Line(lineB)
	uDef := m.Line(lineDef)
	if len(uA) != 1 || uA[0].Through != "acct-a" {
		t.Fatalf("lineA Through = %+v, want acct-a", uA)
	}
	if len(uB) != 1 || uB[0].Through != "acct-b" {
		t.Fatalf("lineB Through = %+v, want acct-b", uB)
	}
	if len(uDef) != 1 || uDef[0].Through != "" {
		t.Fatalf("lineDef Through = %+v, want empty", uDef)
	}
	_ = app.Usage{}
}
