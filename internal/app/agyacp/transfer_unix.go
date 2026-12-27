//go:build linux || darwin

package agyacp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	_ "modernc.org/sqlite"
)

const (
	transfersDirName    = "transfers"
	transferStagePrefix = ".transfer-"
	transferBackPrefix  = ".transfer-backup-"
	transferLockTimeout = 2 * time.Second
	sqliteCopyTimeout   = 15 * time.Second
	maxBrainFiles       = 10000
	maxBrainBytes       = 512 << 20
	maxAnnotationBytes  = 64 << 20
)

var (
	errSessionBusy = errors.New("agy-acp: session is busy")
)

type transferRecord struct {
	Owner    string                     `json:"owner"`
	Pending  *pendingTransfer           `json:"pending,omitempty"`
	Accounts map[string]sessionSnapshot `json:"accounts,omitempty"`
}

type pendingTransfer struct {
	From   string           `json:"from"`
	To     string           `json:"to"`
	Staged *sessionSnapshot `json:"staged,omitempty"`
}

type sessionSnapshot struct {
	DBHash         string            `json:"db_hash,omitempty"`
	HasAnnotations bool              `json:"has_annotations,omitempty"`
	AnnHash        string            `json:"ann_hash,omitempty"`
	BrainFiles     map[string]string `json:"brain_files,omitempty"`
	MaxMtimeNs     int64             `json:"max_mtime_ns,omitempty"`
}

// AccountSwitchSupported declares that this plugin can transfer idle started
// sessions between local accounts on Linux and macOS.
func (a *Agent) AccountSwitchSupported() bool { return true }

// validNativeID restricts native session ids to a single safe path component.
func validNativeID(native string) bool {
	if native == "" || len(native) > 128 {
		return false
	}
	for i, r := range native {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if i > 0 {
			ok = ok || r == '-' || r == '_'
		}
		if !ok {
			return false
		}
	}
	return true
}

func (a *Agent) transfersDir() (string, error) {
	if a.dir == "" {
		return "", errors.New("agy-acp: plugin directory not configured")
	}
	return ensureDirChain(a.dir, transfersDirName)
}

func (a *Agent) transferRecordPath(native string) (string, error) {
	dir, err := a.transfersDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, native+".json"), nil
}

func (a *Agent) lockNativeTransfer(ctx context.Context, native string) (*os.File, error) {
	dir, err := a.transfersDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, native+".lock")
	limit, cancel := context.WithTimeout(ctx, transferLockTimeout)
	defer cancel()
	for limit.Err() == nil {
		f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
		if err != nil {
			return nil, err
		}
		if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err == nil {
			return f, nil
		} else {
			_ = f.Close()
			if !errors.Is(err, syscall.EWOULDBLOCK) {
				return nil, err
			}
		}
		select {
		case <-limit.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errSessionBusy
}

func readTransferRecord(path string) (*transferRecord, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var rec transferRecord
	if err := json.Unmarshal(b, &rec); err != nil {
		return nil, false, err
	}
	if rec.Accounts == nil {
		rec.Accounts = map[string]sessionSnapshot{}
	}
	return &rec, true, nil
}

func writeTransferRecord(path string, rec *transferRecord) error {
	b, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".rec-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		return err
	}
	cleanup = false
	_ = fsyncDir(dir)
	return nil
}

// checkSessionOwner verifies whether accountID is authorized to run native.
// Returns (authorized, needsSettle). A foreign/terminal session without a
// Vandra transcript recording is always rejected.
func (a *Agent) checkSessionOwner(native, accountID string) (authorized bool, needsSettle bool) {
	path := acpagent.SavedTranscript(a.dir, native).Path
	recOwner, exists := acpagent.RecordingAccount(path)
	if !exists {
		return false, false
	}
	if validNativeID(native) && a.dir != "" {
		recPath := filepath.Join(a.dir, transfersDirName, native+".json")
		if rec, ok, err := readTransferRecord(recPath); err == nil && ok {
			if rec.Owner == accountID {
				return true, rec.Pending != nil
			}
			if rec.Pending != nil && rec.Pending.To == accountID {
				return true, true
			}
			return false, false
		}
	}
	return recOwner == accountID, false
}

// settlePendingOwnership resolves an uncommitted/unfinalized transfer after a
// crash once the Node unambiguously runs the next turn on winnerID.
func (a *Agent) settlePendingOwnership(ctx context.Context, native, winnerID string) {
	if !validNativeID(native) || a.dir == "" {
		return
	}
	lock, err := a.lockNativeTransfer(ctx, native)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	recPath, err := a.transferRecordPath(native)
	if err != nil {
		return
	}
	rec, ok, err := readTransferRecord(recPath)
	if err != nil || !ok || rec.Pending == nil {
		return
	}
	if rec.Pending.To == winnerID {
		rec.Owner = winnerID
		rec.Pending = nil
		_ = writeTransferRecord(recPath, rec)
	} else if rec.Owner == winnerID {
		rec.Pending = nil
		_ = writeTransferRecord(recPath, rec)
	}
}

// AccountTransfer quiesces native on fromProvider and toProvider, copies the
// whitelisted per-session files atomically into toProvider without modifying
// or deleting fromProvider's files, and marks toProvider as a pending target.
func (a *Agent) AccountTransfer(ctx context.Context, native, fromID, toID string) error {
	if !validNativeID(native) {
		return errors.New("agy-acp: invalid native session id")
	}
	if fromID != "" && !uri.ValidID(fromID) {
		return errors.New("agy-acp: invalid source account id")
	}
	if toID != "" && !uri.ValidID(toID) {
		return errors.New("agy-acp: invalid target account id")
	}
	if fromID == toID {
		return nil
	}
	if a.dir == "" {
		return errors.New("agy-acp: plugin directory not configured")
	}
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return errors.New("agy-acp: agent is closed")
	}

	// Lock hierarchy: per-native lock first, then account locks in sorted order.
	nativeLock, err := a.lockNativeTransfer(ctx, native)
	if err != nil {
		return err
	}
	defer func() { _ = nativeLock.Close() }()

	locks, err := a.lockTransferAccounts(ctx, fromID, toID)
	if err != nil {
		return err
	}
	defer func() {
		for i := len(locks) - 1; i >= 0; i-- {
			releaseAccount(locks[i])
		}
	}()

	// Verify ownership before touching any process or file.
	if authorized, _ := a.checkSessionOwner(native, fromID); !authorized {
		return errors.New("agy-acp: session does not belong to source account")
	}

	// Ensure neither account has an active or detached turn on this session,
	// and close native on both runtimes so neither resident process writes it.
	if err := a.quiesceSession(ctx, fromID, native); err != nil {
		return err
	}
	if err := a.quiesceSession(ctx, toID, native); err != nil {
		return err
	}

	srcDir, err := a.accountCLIDir(fromID, false)
	if err != nil {
		return err
	}
	dstDir, err := a.accountCLIDir(toID, true)
	if err != nil {
		return err
	}
	if err := recoverTransfers(dstDir); err != nil {
		return err
	}

	return a.copySessionFiles(ctx, native, fromID, toID, srcDir, dstDir)
}

// AccountTransferFinish finalizes (commit=true) or aborts (commit=false) a
// pending transfer after the Node's state transaction completes or fails.
func (a *Agent) AccountTransferFinish(ctx context.Context, native, fromID, toID string, commit bool) error {
	if !validNativeID(native) {
		return errors.New("agy-acp: invalid native session id")
	}
	if fromID == toID {
		return nil
	}
	nativeLock, err := a.lockNativeTransfer(ctx, native)
	if err != nil {
		return err
	}
	defer func() { _ = nativeLock.Close() }()

	recPath, err := a.transferRecordPath(native)
	if err != nil {
		return err
	}
	rec, ok, err := readTransferRecord(recPath)
	if err != nil || !ok {
		return err
	}
	if rec.Pending == nil || rec.Pending.From != fromID || rec.Pending.To != toID {
		return nil
	}
	if commit {
		rec.Owner = toID
	}
	rec.Pending = nil
	return writeTransferRecord(recPath, rec)
}

func (a *Agent) lockTransferAccounts(ctx context.Context, fromID, toID string) ([]*os.File, error) {
	ids := []string{fromID, toID}
	slices.Sort(ids)
	var locks []*os.File
	releaseAll := func() {
		for i := len(locks) - 1; i >= 0; i-- {
			releaseAccount(locks[i])
		}
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		lock, ready, err := a.beginAccountRead(ctx, id, false)
		if err != nil {
			releaseAll()
			return nil, err
		}
		if lock == nil {
			releaseAll()
			if id == toID {
				return nil, errors.New("agy-acp: target account is not signed in")
			}
			return nil, errors.New("agy-acp: source account directory not found")
		}
		if id == toID && !ready {
			releaseAccount(lock)
			releaseAll()
			return nil, errors.New("agy-acp: target account is not signed in")
		}
		locks = append(locks, lock)
	}
	return locks, nil
}

func (a *Agent) quiesceSession(ctx context.Context, accountID, native string) error {
	if acpagent.HasHeldSession(ctx, a.cfg.Holds, a.holdKey(accountID), accountID, native) {
		return errSessionBusy
	}
	var rt *accountRuntime
	if accountID == "" {
		rt = a.defaultRT
	} else {
		a.mu.Lock()
		rt = a.accounts[accountID]
		a.mu.Unlock()
	}
	if rt == nil {
		return nil
	}
	return rt.acp.CloseSession(ctx, native)
}

func (a *Agent) accountCLIDir(id string, ensure bool) (string, error) {
	if id == "" {
		fi, err := os.Lstat(a.cfg.Home)
		if errors.Is(err, os.ErrNotExist) && ensure {
			if mkErr := os.MkdirAll(a.cfg.Home, 0o700); mkErr != nil {
				return "", mkErr
			}
			fi, err = os.Lstat(a.cfg.Home)
		}
		if err != nil {
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return "", errors.New("agy-acp: default account path is not a real directory")
		}
		return a.cfg.Home, nil
	}
	if ensure {
		return ensureDirChain(a.dir, "accounts", id, "home", ".gemini", "antigravity-cli")
	}
	ok, err := verifyRealDirChain(a.dir, "accounts", id, "home", ".gemini", "antigravity-cli")
	if err != nil {
		return "", err
	}
	if !ok {
		return "", errors.New("agy-acp: source account directory not found")
	}
	return filepath.Join(a.dir, "accounts", id, "home", ".gemini", "antigravity-cli"), nil
}

func (a *Agent) copySessionFiles(ctx context.Context, native, fromID, toID, srcDir, dstDir string) error {
	srcRoot, err := os.OpenRoot(srcDir)
	if err != nil {
		return err
	}
	defer func() { _ = srcRoot.Close() }()
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return err
	}
	defer func() { _ = dstRoot.Close() }()

	// Validate source conversations/<native>.db is a real regular file.
	dbRel := filepath.Join("conversations", native+".db")
	dbInfo, err := statRealRegular(srcRoot, dbRel)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("agy-acp: source session database not found")
		}
		return err
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if _, err := statRealRegular(srcRoot, dbRel+suf); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	suffix := native + "-" + hex.EncodeToString(rnd[:])
	stageRel := transferStagePrefix + suffix
	stageAbs := filepath.Join(dstDir, stageRel)
	if err := dstRoot.Mkdir(stageRel, 0o700); err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(stageAbs) }()

	if hook := a.onBeforeTransferStage; hook != nil {
		if err := hook(native, fromID, toID); err != nil {
			return err
		}
	}

	// Stage 1: Consistent SQLite snapshot of conversations/<native>.db.
	stageConvDir := filepath.Join(stageAbs, "conversations")
	if err := os.Mkdir(stageConvDir, 0o700); err != nil {
		return err
	}
	stagedDB := filepath.Join(stageConvDir, native+".db")
	scratchDir := filepath.Join(stageAbs, ".scratch")
	if err := snapshotSQLite(ctx, filepath.Join(srcDir, dbRel), stagedDB, scratchDir); err != nil {
		return err
	}
	_ = os.RemoveAll(scratchDir)

	dbHash, err := hashFile(stagedDB)
	if err != nil {
		return err
	}
	srcSnap := sessionSnapshot{
		DBHash:     dbHash,
		MaxMtimeNs: dbInfo.ModTime().UnixNano(),
	}
	if walInfo, err := srcRoot.Lstat(dbRel + "-wal"); err == nil && walInfo.ModTime().UnixNano() > srcSnap.MaxMtimeNs {
		srcSnap.MaxMtimeNs = walInfo.ModTime().UnixNano()
	}

	// Stage 2: brain/<native>/ (optional directory tree).
	brainRel := filepath.Join("brain", native)
	hasSrcBrain := false
	if fi, err := srcRoot.Lstat(brainRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return errors.New("agy-acp: source brain path is not a real directory")
		}
		hasSrcBrain = true
		stageBrain := filepath.Join(stageAbs, brainRel)
		if err := os.MkdirAll(stageBrain, 0o700); err != nil {
			return err
		}
		brainFiles, maxMt, err := copyBrainTree(srcRoot, brainRel, stageBrain)
		if err != nil {
			return err
		}
		srcSnap.BrainFiles = brainFiles
		if maxMt > srcSnap.MaxMtimeNs {
			srcSnap.MaxMtimeNs = maxMt
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Stage 3: annotations/<native>.pbtxt (optional regular file).
	annRel := filepath.Join("annotations", native+".pbtxt")
	if fi, err := statRealRegular(srcRoot, annRel); err == nil {
		if fi.Size() > maxAnnotationBytes {
			return errors.New("agy-acp: annotations file exceeds size limit")
		}
		stageAnnDir := filepath.Join(stageAbs, "annotations")
		if err := os.Mkdir(stageAnnDir, 0o700); err != nil {
			return err
		}
		stagedAnn := filepath.Join(stageAnnDir, native+".pbtxt")
		annHash, err := copyRegularFile(srcRoot, annRel, stagedAnn, maxAnnotationBytes)
		if err != nil {
			return err
		}
		srcSnap.HasAnnotations = true
		srcSnap.AnnHash = annHash
		if fi.ModTime().UnixNano() > srcSnap.MaxMtimeNs {
			srcSnap.MaxMtimeNs = fi.ModTime().UnixNano()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	// Read existing transfer provenance record.
	recPath, err := a.transferRecordPath(native)
	if err != nil {
		return err
	}
	rec, _, err := readTransferRecord(recPath)
	if err != nil {
		return err
	}
	if rec == nil {
		rec = &transferRecord{Owner: fromID, Accounts: map[string]sessionSnapshot{}}
	}

	// Inspect target for pre-existing files of the same native id.
	installedSnap := cloneSnapshot(srcSnap)
	hasDst, dstSnap, err := inspectTargetSession(ctx, dstRoot, dstDir, native, filepath.Join(stageAbs, ".inspect"))
	_ = os.RemoveAll(filepath.Join(stageAbs, ".inspect"))
	if err != nil {
		return err
	}
	if hasDst {
		if !snapshotsEqual(dstSnap, srcSnap) {
			prev, known := rec.Accounts[toID]
			matchedPrev := known && targetMatchesRecorded(dstSnap, prev)
			// Also recognize a target left behind by a crash right after swap
			// before accounts[toID] was updated.
			if !matchedPrev && rec.Pending != nil && rec.Pending.To == toID && rec.Pending.Staged != nil && targetMatchesRecorded(dstSnap, *rec.Pending.Staged) {
				known = true
				matchedPrev = true
			}
			if !known {
				return errors.New("agy-acp: target account already has conflicting files for this session")
			}
			if !matchedPrev {
				return errors.New("agy-acp: target account files were modified since last transfer; refusing to overwrite")
			}
			// Preserve any unmodified target-only brain files absent from source.
			for rel, h := range dstSnap.BrainFiles {
				if _, inSrc := installedSnap.BrainFiles[rel]; inSrc {
					continue
				}
				dstFileRel := filepath.Join(brainRel, rel)
				stageFileAbs := filepath.Join(stageAbs, dstFileRel)
				if err := os.MkdirAll(filepath.Dir(stageFileAbs), 0o700); err != nil {
					return err
				}
				copiedHash, err := copyRegularFile(dstRoot, dstFileRel, stageFileAbs, maxBrainBytes)
				if err != nil {
					return err
				}
				if copiedHash != h {
					return errors.New("agy-acp: target brain file changed during transfer")
				}
				if installedSnap.BrainFiles == nil {
					installedSnap.BrainFiles = map[string]string{}
				}
				installedSnap.BrainFiles[rel] = h
				hasSrcBrain = true
			}
			// Preserve unmodified target annotations if source has none.
			if dstSnap.HasAnnotations && !installedSnap.HasAnnotations {
				stageAnnDir := filepath.Join(stageAbs, "annotations")
				if err := os.MkdirAll(stageAnnDir, 0o700); err != nil {
					return err
				}
				copiedHash, err := copyRegularFile(dstRoot, annRel, filepath.Join(stageAnnDir, native+".pbtxt"), maxAnnotationBytes)
				if err != nil {
					return err
				}
				if copiedHash != dstSnap.AnnHash {
					return errors.New("agy-acp: target annotations changed during transfer")
				}
				installedSnap.HasAnnotations = true
				installedSnap.AnnHash = copiedHash
			}
		}
	}

	// Persist pending intent BEFORE installing while keeping rec.Accounts[toID]
	// at its previous snapshot until the swap succeeds, so a failed or
	// interrupted swap that rolls back never invalidates the recorded target.
	// Record fromID's actual on-disk DB hash when no -wal exists so inspecting
	// fromID later as a target matches byte-for-byte without re-vacuuming.
	fromSnap := cloneSnapshot(srcSnap)
	if _, walErr := srcRoot.Lstat(dbRel + "-wal"); errors.Is(walErr, os.ErrNotExist) {
		if h, herr := hashFile(filepath.Join(srcDir, dbRel)); herr == nil {
			fromSnap.DBHash = h
		}
	}
	stagedCopy := cloneSnapshot(installedSnap)
	rec.Owner = fromID
	rec.Pending = &pendingTransfer{From: fromID, To: toID, Staged: &stagedCopy}
	rec.Accounts[fromID] = fromSnap
	if err := writeTransferRecord(recPath, rec); err != nil {
		return err
	}

	if hook := a.onBeforeTransferSwap; hook != nil {
		if err := hook(native, fromID, toID); err != nil {
			rec.Pending = nil
			_ = writeTransferRecord(recPath, rec)
			return err
		}
	}

	if err := a.installStagedSession(dstRoot, dstDir, stageRel, native, hasSrcBrain, installedSnap.HasAnnotations, suffix); err != nil {
		rec.Pending = nil
		_ = writeTransferRecord(recPath, rec)
		return err
	}
	rec.Accounts[toID] = installedSnap
	return writeTransferRecord(recPath, rec)
}

func (a *Agent) installStagedSession(dstRoot *os.Root, dstDir, stageRel, native string, hasBrain, hasAnn bool, suffix string) error {
	// Ensure target parent directories exist as real directories (0700).
	if err := ensureRootDir(dstRoot, "conversations"); err != nil {
		return err
	}
	if hasBrain {
		if err := ensureRootDir(dstRoot, "brain"); err != nil {
			return err
		}
	}
	if hasAnn {
		if err := ensureRootDir(dstRoot, "annotations"); err != nil {
			return err
		}
	}

	backupRel := transferBackPrefix + suffix
	backupAbs := filepath.Join(dstDir, backupRel)
	backupCreated := false
	ensureBackup := func(sub string) error {
		if !backupCreated {
			if err := dstRoot.Mkdir(backupRel, 0o700); err != nil {
				return err
			}
			backupCreated = true
		}
		if sub != "" {
			if err := ensureRootDir(dstRoot, filepath.Join(backupRel, sub)); err != nil {
				return err
			}
		}
		return nil
	}

	// Move any existing target items (including stale -wal and -shm) to backup.
	type movedItem struct{ live, back string }
	var backedUp []movedItem
	var installed []string

	rollback := func() {
		for _, live := range installed {
			_ = dstRoot.RemoveAll(live)
		}
		for i := len(backedUp) - 1; i >= 0; i-- {
			_ = dstRoot.Rename(backedUp[i].back, backedUp[i].live)
		}
		if backupCreated {
			_ = os.RemoveAll(backupAbs)
		}
	}

	moveToBackup := func(sub, rel string) error {
		if _, err := dstRoot.Lstat(rel); errors.Is(err, os.ErrNotExist) {
			return nil
		} else if err != nil {
			return err
		}
		if err := ensureBackup(sub); err != nil {
			return err
		}
		back := filepath.Join(backupRel, rel)
		if err := dstRoot.Rename(rel, back); err != nil {
			return err
		}
		backedUp = append(backedUp, movedItem{live: rel, back: back})
		return nil
	}

	dbRel := filepath.Join("conversations", native+".db")
	for _, rel := range []string{dbRel, dbRel + "-wal", dbRel + "-shm"} {
		if err := moveToBackup("conversations", rel); err != nil {
			rollback()
			return err
		}
	}
	brainRel := filepath.Join("brain", native)
	if hasBrain {
		if err := moveToBackup("brain", brainRel); err != nil {
			rollback()
			return err
		}
	}
	annRel := filepath.Join("annotations", native+".pbtxt")
	if hasAnn {
		if err := moveToBackup("annotations", annRel); err != nil {
			rollback()
			return err
		}
	}

	if hook := a.onMidTransferSwap; hook != nil {
		if err := hook(native); err != nil {
			rollback()
			return err
		}
	}

	// Atomically rename staged files into place.
	installOne := func(rel string) error {
		if err := dstRoot.Rename(filepath.Join(stageRel, rel), rel); err != nil {
			return err
		}
		installed = append(installed, rel)
		return nil
	}
	if err := installOne(dbRel); err != nil {
		rollback()
		return err
	}
	if hasBrain {
		if err := installOne(brainRel); err != nil {
			rollback()
			return err
		}
	}
	if hasAnn {
		if err := installOne(annRel); err != nil {
			rollback()
			return err
		}
	}

	_ = fsyncDir(filepath.Join(dstDir, "conversations"))
	if hasBrain {
		_ = fsyncDir(filepath.Join(dstDir, "brain"))
	}
	if hasAnn {
		_ = fsyncDir(filepath.Join(dstDir, "annotations"))
	}
	if backupCreated {
		_ = os.RemoveAll(backupAbs)
	}
	return nil
}

// recoverTransfers cleans up incomplete staging directories and restores any
// backup left behind by a crash mid-swap.
func recoverTransfers(cliDir string) error {
	entries, err := os.ReadDir(cliDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(cliDir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	// Restore backups first so interrupted swaps revert cleanly to prior target state.
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !strings.HasPrefix(name, transferBackPrefix) {
			continue
		}
		for _, sub := range []string{"conversations", "brain", "annotations"} {
			subDir := filepath.Join(cliDir, name, sub)
			subEntries, err := os.ReadDir(subDir)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				return err
			}
			if err := ensureRootDir(root, sub); err != nil {
				return err
			}
			for _, item := range subEntries {
				liveRel := filepath.Join(sub, item.Name())
				backRel := filepath.Join(name, liveRel)
				_ = root.RemoveAll(liveRel)
				if err := root.Rename(backRel, liveRel); err != nil {
					return err
				}
			}
		}
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	// Remove any leftover incomplete staging directories.
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() && strings.HasPrefix(name, transferStagePrefix) {
			if err := root.RemoveAll(name); err != nil {
				return err
			}
		}
	}
	return nil
}

func hasPendingTransferDirs(cliDir string) (bool, error) {
	entries, err := os.ReadDir(cliDir)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() && (strings.HasPrefix(name, transferStagePrefix) || strings.HasPrefix(name, transferBackPrefix)) {
			return true, nil
		}
	}
	return false, nil
}

func snapshotSQLite(ctx context.Context, srcPath, dstPath, scratchDir string) error {
	tctx, cancel := context.WithTimeout(ctx, sqliteCopyTimeout)
	defer cancel()

	// If -wal exists without -shm, SQLite's read-only open would still create
	// a -shm file in the source directory when writable. Replay on a private
	// scratch copy instead so the source directory is never mutated.
	walPath := srcPath + "-wal"
	shmPath := srcPath + "-shm"
	_, walErr := os.Lstat(walPath)
	_, shmErr := os.Lstat(shmPath)
	if walErr == nil && errors.Is(shmErr, os.ErrNotExist) {
		if err := snapshotSQLiteViaScratch(tctx, srcPath, walPath, dstPath, scratchDir); err != nil {
			return err
		}
		return verifyStagedSQLite(tctx, dstPath)
	}

	// Primary path: read-only VACUUM INTO produces a transactionally consistent
	// standalone copy without modifying the source DB or WAL.
	if err := vacuumIntoReadOnly(tctx, srcPath, dstPath); err != nil {
		return fmt.Errorf("agy-acp: copying session database: %w", err)
	}
	return verifyStagedSQLite(tctx, dstPath)
}

func vacuumIntoReadOnly(ctx context.Context, srcPath, dstPath string) error {
	_ = os.Remove(dstPath)
	u := url.URL{Scheme: "file", Path: srcPath, RawQuery: "mode=ro&_pragma=busy_timeout(1500)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dstPath); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	return nil
}

func snapshotSQLiteViaScratch(ctx context.Context, srcPath, walPath, dstPath, scratchDir string) error {
	beforeDB, err := os.Lstat(srcPath)
	if err != nil || !beforeDB.Mode().IsRegular() {
		return errors.New("agy-acp: source session database is not a regular file")
	}
	beforeWAL, err := os.Lstat(walPath)
	if err != nil || !beforeWAL.Mode().IsRegular() {
		return errors.New("agy-acp: source session WAL is not a regular file")
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return err
	}
	scratchDB := filepath.Join(scratchDir, "session.db")
	if err := copyPlainFile(srcPath, scratchDB); err != nil {
		return err
	}
	if err := copyPlainFile(walPath, scratchDB+"-wal"); err != nil {
		return err
	}
	afterDB, err1 := os.Lstat(srcPath)
	afterWAL, err2 := os.Lstat(walPath)
	if err1 != nil || err2 != nil ||
		afterDB.Size() != beforeDB.Size() || !afterDB.ModTime().Equal(beforeDB.ModTime()) ||
		afterWAL.Size() != beforeWAL.Size() || !afterWAL.ModTime().Equal(beforeWAL.ModTime()) {
		return errors.New("agy-acp: source session database changed during transfer")
	}

	_ = os.Remove(dstPath)
	u := url.URL{Scheme: "file", Path: scratchDB, RawQuery: "_pragma=busy_timeout(1500)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		return fmt.Errorf("agy-acp: replaying session WAL: %w", err)
	}
	if _, err := db.ExecContext(ctx, "VACUUM INTO ?", dstPath); err != nil {
		_ = os.Remove(dstPath)
		return fmt.Errorf("agy-acp: snapshotting session database: %w", err)
	}
	return nil
}

func verifyStagedSQLite(ctx context.Context, path string) error {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(1500)"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	var check string
	if err := db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check); err != nil {
		return fmt.Errorf("agy-acp: verifying session database: %w", err)
	}
	if check != "ok" {
		return fmt.Errorf("agy-acp: copied session database failed integrity check: %s", check)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	return fsyncFile(path)
}

func inspectTargetSession(ctx context.Context, dstRoot *os.Root, dstDir, native, scratchDir string) (exists bool, snap sessionSnapshot, err error) {
	dbRel := filepath.Join("conversations", native+".db")
	if fi, err := statRealRegular(dstRoot, dbRel); err == nil {
		exists = true
		var h string
		if _, walErr := dstRoot.Lstat(dbRel + "-wal"); errors.Is(walErr, os.ErrNotExist) {
			h, err = hashFile(filepath.Join(dstDir, dbRel))
		} else {
			if mkErr := os.MkdirAll(scratchDir, 0o700); mkErr != nil {
				return false, snap, mkErr
			}
			tmpDB := filepath.Join(scratchDir, "dst.db")
			if err = snapshotSQLite(ctx, filepath.Join(dstDir, dbRel), tmpDB, filepath.Join(scratchDir, "wal")); err == nil {
				h, err = hashFile(tmpDB)
			}
		}
		if err != nil {
			return false, snap, err
		}
		snap.DBHash = h
		snap.MaxMtimeNs = fi.ModTime().UnixNano()
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, err
	}

	brainRel := filepath.Join("brain", native)
	if fi, err := dstRoot.Lstat(brainRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false, snap, errors.New("agy-acp: target brain path is not a real directory")
		}
		exists = true
		files, maxMt, err := hashBrainTree(dstRoot, brainRel)
		if err != nil {
			return false, snap, err
		}
		snap.BrainFiles = files
		if maxMt > snap.MaxMtimeNs {
			snap.MaxMtimeNs = maxMt
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, err
	}

	annRel := filepath.Join("annotations", native+".pbtxt")
	if fi, err := statRealRegular(dstRoot, annRel); err == nil {
		exists = true
		h, err := hashRootFile(dstRoot, annRel, maxAnnotationBytes)
		if err != nil {
			return false, snap, err
		}
		snap.HasAnnotations = true
		snap.AnnHash = h
		if fi.ModTime().UnixNano() > snap.MaxMtimeNs {
			snap.MaxMtimeNs = fi.ModTime().UnixNano()
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, err
	}

	return exists, snap, nil
}

func snapshotsEqual(a, b sessionSnapshot) bool {
	if a.DBHash != b.DBHash || a.HasAnnotations != b.HasAnnotations || a.AnnHash != b.AnnHash {
		return false
	}
	if len(a.BrainFiles) != len(b.BrainFiles) {
		return false
	}
	for k, v := range a.BrainFiles {
		if b.BrainFiles[k] != v {
			return false
		}
	}
	return true
}

// targetMatchesRecorded checks that target has not gained untracked or modified
// content since recorded was captured.
func targetMatchesRecorded(cur, recorded sessionSnapshot) bool {
	if cur.DBHash != recorded.DBHash {
		return false
	}
	if cur.HasAnnotations != recorded.HasAnnotations || cur.AnnHash != recorded.AnnHash {
		return false
	}
	for rel, h := range cur.BrainFiles {
		if recorded.BrainFiles[rel] != h {
			return false
		}
	}
	return true
}

func cloneSnapshot(in sessionSnapshot) sessionSnapshot {
	out := in
	if in.BrainFiles != nil {
		out.BrainFiles = make(map[string]string, len(in.BrainFiles))
		for k, v := range in.BrainFiles {
			out.BrainFiles[k] = v
		}
	}
	return out
}

func statRealRegular(root *os.Root, rel string) (os.FileInfo, error) {
	fi, err := root.Lstat(rel)
	if err != nil {
		return nil, err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("agy-acp: %s is not a regular file", rel)
	}
	return fi, nil
}

func ensureRootDir(root *os.Root, rel string) error {
	fi, err := root.Lstat(rel)
	if errors.Is(err, os.ErrNotExist) {
		if mkErr := root.Mkdir(rel, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
			return mkErr
		}
		fi, err = root.Lstat(rel)
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
		return fmt.Errorf("agy-acp: %s is not a real directory", rel)
	}
	return nil
}

func copyBrainTree(srcRoot *os.Root, brainRel, dstAbs string) (map[string]string, int64, error) {
	hashes := map[string]string{}
	var totalBytes int64
	var maxMtime int64
	var walk func(sub string) error
	walk = func(sub string) error {
		curRel := brainRel
		if sub != "" {
			curRel = filepath.Join(brainRel, sub)
		}
		f, err := srcRoot.Open(curRel)
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			childSub := name
			if sub != "" {
				childSub = filepath.Join(sub, name)
			}
			childRel := filepath.Join(brainRel, childSub)
			fi, err := srcRoot.Lstat(childRel)
			if err != nil {
				return err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("agy-acp: refusing to follow symlink %s", childRel)
			}
			if fi.IsDir() {
				if err := os.Mkdir(filepath.Join(dstAbs, childSub), 0o700); err != nil {
					return err
				}
				if err := walk(childSub); err != nil {
					return err
				}
				continue
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("agy-acp: refusing to copy non-regular file %s", childRel)
			}
			if len(hashes) >= maxBrainFiles {
				return errors.New("agy-acp: session brain directory exceeds file count limit")
			}
			totalBytes += fi.Size()
			if totalBytes > maxBrainBytes {
				return errors.New("agy-acp: session brain directory exceeds size limit")
			}
			h, err := copyRegularFile(srcRoot, childRel, filepath.Join(dstAbs, childSub), maxBrainBytes)
			if err != nil {
				return err
			}
			hashes[filepath.ToSlash(childSub)] = h
			if mt := fi.ModTime().UnixNano(); mt > maxMtime {
				maxMtime = mt
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, 0, err
	}
	return hashes, maxMtime, nil
}

func hashBrainTree(root *os.Root, brainRel string) (map[string]string, int64, error) {
	hashes := map[string]string{}
	var totalBytes int64
	var maxMtime int64
	var walk func(sub string) error
	walk = func(sub string) error {
		curRel := brainRel
		if sub != "" {
			curRel = filepath.Join(brainRel, sub)
		}
		f, err := root.Open(curRel)
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			childSub := name
			if sub != "" {
				childSub = filepath.Join(sub, name)
			}
			childRel := filepath.Join(brainRel, childSub)
			fi, err := root.Lstat(childRel)
			if err != nil {
				return err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("agy-acp: refusing to follow symlink %s", childRel)
			}
			if fi.IsDir() {
				if err := walk(childSub); err != nil {
					return err
				}
				continue
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("agy-acp: refusing to inspect non-regular file %s", childRel)
			}
			if len(hashes) >= maxBrainFiles {
				return errors.New("agy-acp: target brain directory exceeds file count limit")
			}
			totalBytes += fi.Size()
			if totalBytes > maxBrainBytes {
				return errors.New("agy-acp: target brain directory exceeds size limit")
			}
			h, err := hashRootFile(root, childRel, maxBrainBytes)
			if err != nil {
				return err
			}
			hashes[filepath.ToSlash(childSub)] = h
			if mt := fi.ModTime().UnixNano(); mt > maxMtime {
				maxMtime = mt
			}
		}
		return nil
	}
	if err := walk(""); err != nil {
		return nil, 0, err
	}
	return hashes, maxMtime, nil
}

func copyRegularFile(srcRoot *os.Root, srcRel, dstAbs string, maxBytes int64) (string, error) {
	in, err := srcRoot.Open(srcRel)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dstAbs, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, maxBytes+1))
	syncErr := out.Sync()
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstAbs)
		return "", copyErr
	}
	if n > maxBytes {
		_ = os.Remove(dstAbs)
		return "", errors.New("agy-acp: file exceeds size limit")
	}
	if syncErr != nil {
		_ = os.Remove(dstAbs)
		return "", syncErr
	}
	if closeErr != nil {
		_ = os.Remove(dstAbs)
		return "", closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyPlainFile(src, dst string) error {
	in, err := os.OpenFile(src, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dst)
		return copyErr
	}
	return closeErr
}

func hashFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func hashRootFile(root *os.Root, rel string, maxBytes int64) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", err
	}
	if n > maxBytes {
		return "", errors.New("agy-acp: file exceeds size limit")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func fsyncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	_ = f.Close()
	return err
}

func fsyncDir(path string) error {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	_ = f.Close()
	if errors.Is(err, syscall.EINVAL) || errors.Is(err, fs.ErrInvalid) {
		return nil
	}
	return err
}
