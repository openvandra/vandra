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
	line := `{"id":"1","kind":"user","text":"hello"}` + "\n"
	if accountID != "" {
		line = `{"id":"1","account":"` + accountID + `","kind":"user","text":"hello"}` + "\n"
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

func TestAccountTransferWhitelistSQLiteWALAndPermissions(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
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
	// Decoys in A that MUST NOT be copied.
	if err := os.WriteFile(filepath.Join(cliA, "settings.json"), []byte(`{"from":"A"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliA, "conversation_summaries.db"), []byte("summary-A"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cliA, "conversations", "other.db"), []byte("other-session"), 0o600); err != nil {
		t.Fatal(err)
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
	if _, err := os.Lstat(dbA); err != nil {
		t.Fatalf("source DB missing after transfer: %v", err)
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

	// Finalize commit -> B is sole owner, A is no longer authorized, journal cleared.
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatalf("AccountTransferFinish: %v", err)
	}
	if ok, settle := a.checkSessionOwner(native, idB); !ok || settle {
		t.Fatalf("after commit: B=(%v,%v), want (true,false)", ok, settle)
	}
	if ok, _ := a.checkSessionOwner(native, idA); ok {
		t.Fatal("after commit: old account A remained authorized")
	}
	if _, err := os.Lstat(filepath.Join(pluginDir, transfersDirName, transferJournalFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal not removed after clean finish: %v", err)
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

	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("A->B: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatalf("A->B finish: %v", err)
	}

	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"t2-on-B"}, false)
	if err := os.WriteFile(filepath.Join(cliB, "brain", native, "fromB.md"), []byte("artifact-B"), 0o600); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(filepath.Join(cliB, "brain", native, "fromA.md"))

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

	// Out-of-band modification on target MUST refuse.
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"rogue-on-B"}, false)
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err == nil || !strings.Contains(err.Error(), "modified") {
		t.Fatalf("expected conflict refusal on diverged target, got %v", err)
	}

	// Untracked conflicting files on target MUST refuse.
	native2 := "untracked-conflict"
	seedTranscript(t, pluginDir, native2, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native2+".db"), []string{"source-data"}, false)
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native2+".db"), []string{"different-target-data"}, false)
	if err := a.AccountTransfer(t.Context(), native2, idA, idB); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Fatalf("expected conflicting refusal, got %v", err)
	}
}

// Regression test for WAL vs checkpointed non-WAL hash consistency on A->B->A.
func TestAccountTransferRoundTripAcrossWALCheckpoint(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "wal-roundtrip-session"
	seedTranscript(t, pluginDir, native, idA)

	// Open A's DB in WAL mode with uncheckpointed WAL frames while A -> B runs.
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

	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		_ = liveA.Close()
		t.Fatalf("A->B with active WAL: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		_ = liveA.Close()
		t.Fatalf("A->B finish: %v", err)
	}

	// Closing A's DB checkpoints and removes -wal; raw bytes of dbA now differ
	// from VACUUM INTO output, but canonical SQLite content is identical.
	if err := liveA.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dbA + "-wal"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected A's -wal to be checkpointed away, got err=%v", err)
	}

	// Advance conversation on B, then switch B -> A.
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", native+".db"), []string{"t2-on-B"}, false)
	if err := a.AccountTransfer(t.Context(), native, idB, idA); err != nil {
		t.Fatalf("B->A after A checkpointed WAL: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idB, idA, true); err != nil {
		t.Fatalf("B->A finish: %v", err)
	}
	got := readSessionSQLiteRows(t, dbA)
	if len(got) != 2 || got[0] != "t1-wal-on-A" || got[1] != "t2-on-B" {
		t.Fatalf("A rows after A->B->A = %v, want [t1-wal-on-A t2-on-B]", got)
	}
}

// Regression test: startup recovery and transfers NEVER scan or touch user
// directories matching `.transfer-*` or `.transfer-backup-*`.
func TestAccountTransferPreservesUserTransferDirs(t *testing.T) {
	pluginDir := t.TempDir()
	realHome := t.TempDir()
	defaultCLI := filepath.Join(realHome, ".gemini", "antigravity-cli")
	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")

	// Seed user-owned .transfer-notes/ and unrelated .transfer-backup-old/ in
	// both default CLI dir and added account CLI dir.
	for _, cliDir := range []string{defaultCLI, cliA} {
		notesFile := filepath.Join(cliDir, ".transfer-notes", "todo.txt")
		if err := os.MkdirAll(filepath.Dir(notesFile), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(notesFile, []byte("keep my notes"), 0o600); err != nil {
			t.Fatal(err)
		}
		// Unrelated backup dir pointing at another live DB that MUST NOT be overwritten.
		liveOther := filepath.Join(cliDir, "conversations", "other-live.db")
		seedSessionSQLite(t, liveOther, []string{"live-new-history"}, false)
		oldBack := filepath.Join(cliDir, ".transfer-backup-old", "conversations", "other-live.db")
		seedSessionSQLite(t, oldBack, []string{"stale-old-backup"}, false)
	}

	// Startup recovery runs inside New().
	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")

	// Also perform a real transfer into defaultCLI and into cliA.
	native := "user-dir-safe-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"t1"}, false)
	if err := a.AccountTransfer(t.Context(), native, idA, ""); err != nil {
		t.Fatalf("A->default: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, "", true); err != nil {
		t.Fatalf("A->default finish: %v", err)
	}
	if err := a.AccountTransfer(t.Context(), native, "", idA); err != nil {
		t.Fatalf("default->A: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, "", idA, true); err != nil {
		t.Fatalf("default->A finish: %v", err)
	}

	// Verify every user directory and unrelated live DB is completely untouched.
	for _, cliDir := range []string{defaultCLI, cliA} {
		b, err := os.ReadFile(filepath.Join(cliDir, ".transfer-notes", "todo.txt"))
		if err != nil || string(b) != "keep my notes" {
			t.Fatalf("%s/.transfer-notes corrupted: %q, %v", cliDir, b, err)
		}
		if got := readSessionSQLiteRows(t, filepath.Join(cliDir, "conversations", "other-live.db")); len(got) != 1 || got[0] != "live-new-history" {
			t.Fatalf("%s live other-live.db overwritten by unrelated backup dir: %v", cliDir, got)
		}
		if _, err := os.Stat(filepath.Join(cliDir, ".transfer-backup-old", "conversations", "other-live.db")); err != nil {
			t.Fatalf("%s/.transfer-backup-old deleted: %v", cliDir, err)
		}
	}
}

// Helper subprocess invoked by TestAccountTransferRealProcessKillAtEveryPhase
// to simulate an abrupt SIGKILL at each persisted manifest phase.
func TestTransferCrashHelper(t *testing.T) {
	mode := os.Getenv("VANDRA_TRANSFER_CRASH_MODE")
	if mode == "" {
		return
	}
	pluginDir := os.Getenv("VANDRA_TRANSFER_PLUGIN_DIR")
	realHome := os.Getenv("VANDRA_TRANSFER_REAL_HOME")
	native := os.Getenv("VANDRA_TRANSFER_NATIVE")
	fromID := os.Getenv("VANDRA_TRANSFER_FROM")
	toID := os.Getenv("VANDRA_TRANSFER_TO")

	a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
	killSelf := func() {
		_ = syscall.Kill(os.Getpid(), syscall.SIGKILL)
		time.Sleep(time.Second)
	}

	switch mode {
	case "staged", "installing", "installed":
		a.onTransferPhase = func(phase, _ string) error {
			if phase == mode {
				killSelf()
			}
			return nil
		}
		_ = a.AccountTransfer(t.Context(), native, fromID, toID)
	case "mid-installing-after-db":
		a.onAfterInstallFile = func(rel string) error {
			if strings.HasPrefix(rel, "conversations/") {
				killSelf()
			}
			return nil
		}
		_ = a.AccountTransfer(t.Context(), native, fromID, toID)
	case "committed":
		if err := a.AccountTransfer(t.Context(), native, fromID, toID); err != nil {
			t.Fatal(err)
		}
		a.onTransferPhase = func(phase, _ string) error {
			if phase == string(phaseCommitted) {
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
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatalf("crash subprocess (%s) exited 0 unexpectedly:\n%s", mode, out)
	}
}

// Regression test: real SIGKILL at every persisted phase + restart recovery,
// including first-time partial install retry and failed cleanup preservation.
func TestAccountTransferRealProcessKillAtEveryPhase(t *testing.T) {
	// 1. Kill after phaseStaged: target untouched, stage dir cleaned on restart.
	t.Run("kill_staged", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-staged"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

		runCrashSubprocess(t, "staged", pluginDir, realHome, native, idA, idB)

		// Restart fresh Agent: recovery removes stage dir and leaves B clean.
		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if _, err := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target DB created after kill at staged: %v", err)
		}
		// Retry transfer succeeds cleanly.
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatalf("retry after staged kill: %v", err)
		}
		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatal(err)
		}
	})

	// 1b. Kill right after phaseInstalling persisted (before any file moves).
	t.Run("kill_installing_before_move", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-installing-pre"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

		runCrashSubprocess(t, "installing", pluginDir, realHome, native, idA, idB)

		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if _, err := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("target DB created after kill before move: %v", err)
		}
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatalf("retry after installing kill: %v", err)
		}
		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatal(err)
		}
	})

	// 2. Kill mid-installing on FIRST-TIME transfer (after DB moved into target,
	//    BEFORE brain moved): restart undoes partial DB and retry A->B succeeds!
	t.Run("kill_mid_installing_first_time_allows_retry", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-first-half"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"first-v1"}, false)
		brainA := filepath.Join(cliA, "brain", native, "plan.md")
		if err := os.MkdirAll(filepath.Dir(brainA), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(brainA, []byte("my plan"), 0o600); err != nil {
			t.Fatal(err)
		}

		runCrashSubprocess(t, "mid-installing-after-db", pluginDir, realHome, native, idA, idB)
		// Confirm partial state existed on disk right after SIGKILL (DB present, brain missing).
		if _, err := os.Stat(filepath.Join(cliB, "conversations", native+".db")); err != nil {
			t.Fatalf("expected partial DB before restart: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(cliB, "brain", native, "plan.md")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("expected brain missing before restart: %v", err)
		}

		// Restart fresh Agent: undoes partial DB so target is clean.
		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if _, err := os.Lstat(filepath.Join(cliB, "conversations", native+".db")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("partial first-time DB was not undone on restart: %v", err)
		}
		// Retry A -> B succeeds with BOTH DB and brain intact!
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatalf("retry A->B after first-time mid-install kill failed: %v", err)
		}
		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatal(err)
		}
		if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 1 || rows[0] != "first-v1" {
			t.Fatalf("rows after retry = %v", rows)
		}
		if b, err := os.ReadFile(filepath.Join(cliB, "brain", native, "plan.md")); err != nil || string(b) != "my plan" {
			t.Fatalf("brain after retry = %q, %v", b, err)
		}
	})

	// 3. Kill mid-installing on OVERWRITE transfer: restart restores prior v1 from backup!
	t.Run("kill_mid_installing_overwrite_restores_backup", func(t *testing.T) {
		pluginDir, realHome := t.TempDir(), t.TempDir()
		idA, idB := uri.NewID().String(), uri.NewID().String()
		cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
		cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
		native := "kill-overwrite-half"
		seedTranscript(t, pluginDir, native, idA)
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)
		brainA := filepath.Join(cliA, "brain", native, "plan.md")
		if err := os.MkdirAll(filepath.Dir(brainA), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(brainA, []byte("plan-v1"), 0o600); err != nil {
			t.Fatal(err)
		}

		// Seed B with v1 via A->B->A.
		seed, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if err := seed.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatal(err)
		}
		if err := seed.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatal(err)
		}
		if err := seed.AccountTransfer(t.Context(), native, idB, idA); err != nil {
			t.Fatal(err)
		}
		if err := seed.AccountTransferFinish(t.Context(), native, idB, idA, true); err != nil {
			t.Fatal(err)
		}
		seed.Close()

		// Advance A to v2, then SIGKILL mid-install on A->B.
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
		if err := os.WriteFile(brainA, []byte("plan-v2"), 0o600); err != nil {
			t.Fatal(err)
		}
		runCrashSubprocess(t, "mid-installing-after-db", pluginDir, realHome, native, idA, idB)

		// Restart fresh Agent: B must be cleanly rolled back to v1!
		a, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
		if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 1 || rows[0] != "v1" {
			t.Fatalf("B DB after overwrite-kill recovery = %v, want [v1]", rows)
		}
		if b, err := os.ReadFile(filepath.Join(cliB, "brain", native, "plan.md")); err != nil || string(b) != "plan-v1" {
			t.Fatalf("B brain after overwrite-kill recovery = %q, %v, want plan-v1", b, err)
		}
		// Retry A->B now succeeds cleanly.
		if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatalf("retry A->B after rollback: %v", err)
		}
		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatal(err)
		}
		if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 2 || rows[1] != "v2" {
			t.Fatalf("B rows after retry = %v, want [v1 v2]", rows)
		}
	})

	// 4 & 5. Kill AFTER phaseInstalled and AFTER phaseCommitted: restart MUST
	//        NEVER overwrite new v2 with old v1 backup; only cleans stage/backup!
	for _, phaseMode := range []string{"installed", "committed"} {
		t.Run("kill_after_"+phaseMode+"_keeps_new_history", func(t *testing.T) {
			pluginDir, realHome := t.TempDir(), t.TempDir()
			idA, idB := uri.NewID().String(), uri.NewID().String()
			cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
			cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")
			native := "kill-after-" + phaseMode
			seedTranscript(t, pluginDir, native, idA)
			seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v1"}, false)

			seed, _ := newTransferTestAgentAt(t, pluginDir, realHome, "")
			if err := seed.AccountTransfer(t.Context(), native, idA, idB); err != nil {
				t.Fatal(err)
			}
			if err := seed.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
				t.Fatal(err)
			}
			if err := seed.AccountTransfer(t.Context(), native, idB, idA); err != nil {
				t.Fatal(err)
			}
			if err := seed.AccountTransferFinish(t.Context(), native, idB, idA, true); err != nil {
				t.Fatal(err)
			}
			seed.Close()

			// Advance A to v2 and kill right after phaseInstalled / phaseCommitted.
			seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)
			runCrashSubprocess(t, phaseMode, pluginDir, realHome, native, idA, idB)

			// Restart fresh Agent: MUST keep [v1, v2] on B and remove backup/stage dirs!
			_, _ = newTransferTestAgentAt(t, pluginDir, realHome, "")
			if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 2 || rows[1] != "v2" {
				t.Fatalf("after %s kill recovery, B rows = %v, want [v1 v2] (backup must NOT overwrite!)", phaseMode, rows)
			}
			entries, _ := os.ReadDir(cliB)
			for _, e := range entries {
				if strings.HasPrefix(e.Name(), transferStagePrefix) || strings.HasPrefix(e.Name(), transferBackPrefix) {
					t.Fatalf("leftover transfer dir %q not cleaned after %s recovery", e.Name(), phaseMode)
				}
			}
		})
	}

	// 6. Cleanup failure during phaseCleaning: does not fail usage, never
	//    restores old backup on restart, and cleans up once writable again.
	t.Run("cleanup_failure_never_restores_backup_and_retries_later", func(t *testing.T) {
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
		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatal(err)
		}
		if err := a.AccountTransfer(t.Context(), native, idB, idA); err != nil {
			t.Fatal(err)
		}
		if err := a.AccountTransferFinish(t.Context(), native, idB, idA, true); err != nil {
			t.Fatal(err)
		}
		seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"v2"}, false)

		if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
			t.Fatal(err)
		}
		// Locate backup dir from journal and make its conversations subdir read-only
		// so RemoveAll fails during AccountTransferFinish cleanup.
		j, _, err := a.readJournal()
		if err != nil || j.Active == nil {
			t.Fatalf("expected active journal entry, got %+v, %v", j, err)
		}
		backConv := filepath.Join(cliB, j.Active.BackupDir, "conversations")
		if err := os.Chmod(backConv, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(backConv, 0o700) })

		// Finish MUST still succeed (cleanup failure deferred to PendingClean).
		if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
			t.Fatalf("AccountTransferFinish failed on cleanup error: %v", err)
		}
		a.Close()

		// Restore permissions and restart fresh Agent: MUST NOT overwrite v2
		// with old v1 backup, and MUST clean the leftover backup dir!
		if err := os.Chmod(backConv, 0o700); err != nil {
			t.Fatal(err)
		}
		_, _ = newTransferTestAgentAt(t, pluginDir, realHome, "")
		if rows := readSessionSQLiteRows(t, filepath.Join(cliB, "conversations", native+".db")); len(rows) != 2 || rows[1] != "v2" {
			t.Fatalf("B rows after deferred cleanup = %v, want [v1 v2]", rows)
		}
		if _, err := os.Lstat(filepath.Join(cliB, j.Active.BackupDir)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("backup dir not cleaned on restart retry: %v", err)
		}
	})
}

// Regression test: two sessions concurrently switching into the SAME account
// (default "" and added account B) serialize under the single transfer lock
// without corrupting or rolling back each other's installed DB, and return
// bounded busy when the lock is held.
func TestAccountTransferConcurrentIntoSameAndDefaultAccount(t *testing.T) {
	a, pluginDir, defaultCLI := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	cliB := prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	// Seed s1 with prior v1 in defaultCLI and newer v2 in cliA; seed s2 in cliB.
	s1, s2 := "conc-def-s1", "conc-def-s2"
	seedTranscript(t, pluginDir, s1, "")
	seedTranscript(t, pluginDir, s2, idB)
	seedSessionSQLite(t, filepath.Join(defaultCLI, "conversations", s1+".db"), []string{"s1-v1"}, false)
	if err := a.AccountTransfer(t.Context(), s1, "", idA); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransferFinish(t.Context(), s1, "", idA, true); err != nil {
		t.Fatal(err)
	}
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", s1+".db"), []string{"s1-v2"}, false)
	seedSessionSQLite(t, filepath.Join(cliB, "conversations", s2+".db"), []string{"s2-v1"}, false)

	// 1. Pause s1 right after phaseInstalled (while backup of s1-v1 still exists
	//    in defaultCLI) and concurrently launch s2 -> defaultCLI with short ctx:
	//    s2 MUST block on the single transfer lock and fail with bounded busy
	//    (never rolling back s1-v2!).
	inInstalled := make(chan struct{})
	releaseS1 := make(chan struct{})
	a.onTransferPhase = func(phase, _ string) error {
		if phase == string(phaseInstalled) {
			close(inInstalled)
			<-releaseS1
		}
		return nil
	}

	s1Done := make(chan error, 1)
	go func() {
		s1Done <- a.AccountTransfer(t.Context(), s1, idA, "")
	}()
	<-inInstalled

	shortCtx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if err := a.AccountTransfer(shortCtx, s2, idB, ""); err == nil {
		t.Fatal("second concurrent transfer into default account did not wait on plugin-wide transfer lock")
	}
	close(releaseS1)
	if err := <-s1Done; err != nil {
		t.Fatalf("s1 transfer failed: %v", err)
	}
	a.onTransferPhase = nil
	if err := a.AccountTransferFinish(t.Context(), s1, idA, "", true); err != nil {
		t.Fatal(err)
	}
	// s1's new history [s1-v1, s1-v2] MUST be intact in defaultCLI!
	if rows := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", s1+".db")); len(rows) != 2 || rows[1] != "s1-v2" {
		t.Fatalf("s1 rows in defaultCLI = %v, want [s1-v1 s1-v2]", rows)
	}

	// 2. Now run s2 -> default and s3 -> default concurrently without hooks:
	//    both serialize cleanly under the single transfer lock and succeed.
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
	if rows := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", s2+".db")); len(rows) != 1 || rows[0] != "s2-v1" {
		t.Fatalf("s2 rows = %v", rows)
	}
	if rows := readSessionSQLiteRows(t, filepath.Join(defaultCLI, "conversations", s3+".db")); len(rows) != 1 || rows[0] != "s3-v1" {
		t.Fatalf("s3 rows = %v", rows)
	}
}

// Regression test: checkAccountRead ignores transfer directories so unrelated
// sessions on the target account continue working while a transfer is in flight.
func TestAccountTransferCheckAccountReadDoesNotBlockUnrelatedSession(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	_ = prepareSignedInAccount(t, pluginDir, idB, "b@example.com")

	native := "unrelated-read-ok"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"t1"}, false)

	inInstalling := make(chan struct{})
	release := make(chan struct{})
	a.onTransferPhase = func(phase, _ string) error {
		if phase == string(phaseInstalling) {
			close(inInstalling)
			<-release
		}
		return nil
	}

	done := make(chan error, 1)
	go func() {
		done <- a.AccountTransfer(t.Context(), native, idA, idB)
	}()
	<-inInstalling

	// Unrelated session on B acquires beginAccountRead while stage dir exists
	// in B and transfer holds LOCK_SH on accounts/B. Must succeed immediately!
	lock, ready, err := a.beginAccountRead(t.Context(), idB, false)
	if err != nil || lock == nil || !ready {
		close(release)
		t.Fatalf("unrelated beginAccountRead during transfer failed: lock=%v ready=%v err=%v", lock, ready, err)
	}
	releaseAccount(lock)

	close(release)
	if err := <-done; err != nil {
		t.Fatalf("transfer failed: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatal(err)
	}
}

// Regression test: pure directory locking during AccountTransfer MUST NOT
// create, hardlink, read, or modify credential files in either account.
func TestAccountTransferPureDirLockDoesNotTouchTokens(t *testing.T) {
	a, pluginDir, _ := newTransferTestAgent(t)
	idA := uri.NewID().String()
	idB := uri.NewID().String()

	// Write ONLY a single legacy oauthTokenFile (no unifiedTokenFile!) in both
	// accounts so any accidental prepareTokens/os.Link call is immediately caught.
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

	tokenState := func(dir string) (names []string, ino uint64, nlink uint64) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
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
		t.Fatalf("unexpected initial token state: A=(%v,%d) B=(%v,%d)", namesABefore, nlinkABefore, namesBBefore, nlinkBBefore)
	}

	// 1. Even a rejected transfer (wrong owner) must NOT touch token files.
	if err := a.AccountTransfer(t.Context(), "foreign-session", idA, idB); err == nil {
		t.Fatal("expected ownership rejection")
	}
	// 2. An authorized transfer must NOT create unifiedTokenFile or hardlinks.
	native := "pure-lock-session"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"hello"}, false)
	if err := a.AccountTransfer(t.Context(), native, idA, idB); err != nil {
		t.Fatalf("AccountTransfer: %v", err)
	}
	if err := a.AccountTransferFinish(t.Context(), native, idA, idB, true); err != nil {
		t.Fatal(err)
	}

	namesAAfter, inoAAfter, nlinkAAfter := tokenState(cliA)
	namesBAfter, inoBAfter, nlinkBAfter := tokenState(cliB)
	if !slices.Equal(namesABefore, namesAAfter) || inoABefore != inoAAfter || nlinkAAfter != 1 {
		t.Fatalf("source token mutated: before=(%v,ino=%d,nlink=%d) after=(%v,ino=%d,nlink=%d)",
			namesABefore, inoABefore, nlinkABefore, namesAAfter, inoAAfter, nlinkAAfter)
	}
	if !slices.Equal(namesBBefore, namesBAfter) || inoBBefore != inoBAfter || nlinkBAfter != 1 {
		t.Fatalf("target token mutated: before=(%v,ino=%d,nlink=%d) after=(%v,ino=%d,nlink=%d)",
			namesBBefore, inoBBefore, nlinkBBefore, namesBAfter, inoBAfter, nlinkBAfter)
	}

	// 3. Exclusive lock on target account directory still causes bounded refusal.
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

// Regression test: quiesceSession fails closed when a leftover holder socket
// exists without a read-only inspect endpoint (covers default "" and added id).
func TestAccountTransferQuiesceFailsClosedOnUninspectableHolder(t *testing.T) {
	pluginDir := t.TempDir()
	realHome := t.TempDir()
	holdsDir := t.TempDir()
	a, defaultCLI := newTransferTestAgentAt(t, pluginDir, realHome, holdsDir)

	idA := uri.NewID().String()
	cliA := prepareSignedInAccount(t, pluginDir, idA, "a@example.com")
	native := "legacy-holder-check"
	seedTranscript(t, pluginDir, native, idA)
	seedSessionSQLite(t, filepath.Join(cliA, "conversations", native+".db"), []string{"hi"}, false)

	// Place a fake main holder socket for the DEFAULT login (hashed from a.dir)
	// with no .q inspect socket. Switching A -> "" must fail closed!
	sum := sha256.Sum256([]byte(pluginDir))
	defSock := filepath.Join(holdsDir, hex.EncodeToString(sum[:8]))
	if err := os.WriteFile(defSock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := a.AccountTransfer(t.Context(), native, idA, ""); err == nil || !strings.Contains(err.Error(), "cannot confirm held session") {
		t.Fatalf("transfer to default with uninspectable holder = %v, want fail-closed error", err)
	}
	_ = os.Remove(defSock)
	_ = defaultCLI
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
