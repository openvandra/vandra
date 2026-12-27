//go:build linux || darwin

package agyacp

import (
	"cmp"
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
	"maps"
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
	transferLockFile    = "transfer.lock"
	transferStagePrefix = ".transfer-"
	transferLockTimeout = 2 * time.Second
	sqliteCopyTimeout   = 15 * time.Second
	maxBrainFiles       = 10000
	maxAnnotationBytes  = 64 << 20
)

var (
	maxBrainBytes   int64 = 512 << 20 // overridable in tests
	errTransferBusy       = errors.New("agy-acp: account transfer is busy")
)

type transferState string

const (
	stateStaging  transferState = "staging"
	statePrepared transferState = "prepared"
	stateCleaning transferState = "cleaning"
)

// transferRecord is stored per session at <pluginDir>/transfers/<native>.json.
// Once Active reaches statePrepared (all files staged and manifest persisted),
// recovery only rolls forward and never overwrites or deletes external edits.
type transferRecord struct {
	Owner    string                     `json:"owner"`
	Pending  *pendingTransfer           `json:"pending,omitempty"`
	Accounts map[string]sessionSnapshot `json:"accounts,omitempty"`
	Active   *activeTransfer            `json:"active,omitempty"`
	Clean    []cleanupEntry             `json:"clean,omitempty"`
}

type pendingTransfer struct {
	From string `json:"from"`
	To   string `json:"to"`
}

type sessionSnapshot struct {
	DBHash     string            `json:"db_hash,omitempty"`
	AnnHash    string            `json:"ann_hash,omitempty"`
	BrainFiles map[string]string `json:"brain_files,omitempty"`
}

type transferFile struct {
	Rel           string `json:"rel"`
	ExistedBefore bool   `json:"existed_before,omitempty"`
	BeforeHash    string `json:"before_hash,omitempty"`
	AfterHash     string `json:"after_hash,omitempty"`
}

type activeTransfer struct {
	Op       string           `json:"op"`
	From     string           `json:"from"`
	To       string           `json:"to"`
	StageDir string           `json:"stage_dir"`
	State    transferState    `json:"state"`
	Files    []transferFile   `json:"files,omitempty"`
	ToSnap   *sessionSnapshot `json:"to_snap,omitempty"`
}

type cleanupEntry struct {
	Op       string `json:"op"`
	To       string `json:"to"`
	StageDir string `json:"stage_dir"`
}

// AccountSwitchSupported declares that this plugin can transfer idle started
// sessions between local accounts on Linux and macOS.
func (a *Agent) AccountSwitchSupported() bool { return true }

func validNativeID(native string) bool {
	if native == "" || len(native) > 128 {
		return false
	}
	for i, r := range native {
		ok := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || (i > 0 && (r == '-' || r == '_'))
		if !ok {
			return false
		}
	}
	return true
}

func validStageDir(op, name string) bool {
	if len(op) != 16 || name != transferStagePrefix+op {
		return false
	}
	for _, r := range op {
		ok := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f')
		if !ok {
			return false
		}
	}
	return true
}

// validTransferRel validates relative paths identically on write and recovery,
// rejecting "."/".." path components while allowing filenames like "draft..md".
func validTransferRel(native, rel string) bool {
	if !validNativeID(native) || rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) {
		return false
	}
	parts := strings.Split(rel, "/")
	for _, p := range parts {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	switch rel {
	case "conversations/" + native + ".db", "conversations/" + native + ".db-wal",
		"conversations/" + native + ".db-shm", "annotations/" + native + ".pbtxt":
		return true
	}
	return len(parts) >= 3 && parts[0] == "brain" && parts[1] == native
}

// maxBytesForRel applies the same size limits on install and recovery.
// SQLite databases return 0 (streamed without the brain file size cap).
func maxBytesForRel(rel string) int64 {
	if strings.HasPrefix(rel, "conversations/") {
		return 0
	}
	if strings.HasPrefix(rel, "annotations/") {
		return maxAnnotationBytes
	}
	return maxBrainBytes
}

func (a *Agent) transferPath(name string) (string, error) {
	if a.dir == "" {
		return "", errors.New("agy-acp: plugin directory not configured")
	}
	dir, err := ensureDirChain(a.dir, transfersDirName)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

func pollLock(ctx context.Context, timeout time.Duration, busyErr error, try func() (*os.File, error)) (*os.File, error) {
	limit, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for limit.Err() == nil {
		if f, err := try(); err == nil || !errors.Is(err, busyErr) {
			return f, err
		}
		select {
		case <-limit.Done():
		case <-time.After(20 * time.Millisecond):
		}
	}
	return nil, cmp.Or(ctx.Err(), busyErr)
}

func (a *Agent) tryLockTransfer() (*os.File, error) {
	path, err := a.transferPath(transferLockFile)
	if err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errTransferBusy
		}
		return nil, err
	}
	return f, nil
}

func readTransferRecord(path string) (*transferRecord, bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return &transferRecord{Accounts: map[string]sessionSnapshot{}}, false, nil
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
	tmp, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, werr := tmp.Write(b)
	if err := errors.Join(tmp.Chmod(0o600), werr, tmp.Sync(), tmp.Close()); err != nil {
		_ = os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		_ = os.Remove(name)
		return err
	}
	_ = fsyncDir(dir)
	return nil
}

func (a *Agent) phaseHook(phase transferState, op string) error {
	if a.onTransferPhase != nil {
		return a.onTransferPhase(string(phase), op)
	}
	return nil
}

func (a *Agent) forEachTransferRecord(fn func(native, path string)) {
	dir := filepath.Join(a.dir, transfersDirName)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
			if native := strings.TrimSuffix(e.Name(), ".json"); validNativeID(native) {
				fn(native, filepath.Join(dir, e.Name()))
			}
		}
	}
}

// checkSessionOwner reports whether accountID may run native and whether a
// pending transfer needs ownership settlement on the next turn.
func (a *Agent) checkSessionOwner(native, accountID string) (authorized, needsSettle bool) {
	recOwner, exists := acpagent.RecordingAccount(acpagent.SavedTranscript(a.dir, native).Path)
	if !exists {
		return false, false
	}
	if validNativeID(native) && a.dir != "" {
		if rec, ok, err := readTransferRecord(filepath.Join(a.dir, transfersDirName, native+".json")); err == nil && ok {
			if rec.Owner == accountID {
				return true, rec.Pending != nil
			}
			match := rec.Pending != nil && rec.Pending.To == accountID
			return match, match
		}
	}
	return recOwner == accountID, false
}

func (a *Agent) settlePendingOwnership(ctx context.Context, native, winnerID string) {
	if !validNativeID(native) || a.dir == "" {
		return
	}
	lock, err := pollLock(ctx, transferLockTimeout, errTransferBusy, a.tryLockTransfer)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return
	}
	rec, ok, err := readTransferRecord(recPath)
	if err != nil || !ok || rec.Pending == nil {
		return
	}
	if rec.Pending.To == winnerID {
		rec.Owner = winnerID
	} else if rec.Owner != winnerID {
		return
	}
	rec.Pending = nil
	_ = writeTransferRecord(recPath, rec)
}

// recoverAllTransfers runs once at startup without blocking an older live
// generation; each session record recovers independently.
func (a *Agent) recoverAllTransfers() {
	if a.dir == "" {
		return
	}
	lock, err := a.tryLockTransfer()
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	a.forEachTransferRecord(func(native, _ string) {
		_ = a.recoverSessionLocked(context.Background(), native)
	})
}

// discardDeletedAccountTransfers clears unfinished state targeting a confirmed
// deleted account without touching any source account files.
func (a *Agent) discardDeletedAccountTransfers(ctx context.Context, deletedID string) {
	if a.dir == "" || !uri.ValidID(deletedID) {
		return
	}
	lock, err := pollLock(ctx, transferLockTimeout, errTransferBusy, a.tryLockTransfer)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	a.forEachTransferRecord(func(_, path string) {
		if rec, ok, err := readTransferRecord(path); err == nil && ok && pruneDeletedTarget(rec, deletedID) {
			_ = writeTransferRecord(path, rec)
		}
	})
}

func pruneDeletedTarget(rec *transferRecord, targetID string) bool {
	changed := false
	if rec.Active != nil && rec.Active.To == targetID {
		rec.Active, changed = nil, true
	}
	if rec.Pending != nil && rec.Pending.To == targetID {
		rec.Pending, changed = nil, true
	}
	if _, ok := rec.Accounts[targetID]; ok {
		delete(rec.Accounts, targetID)
		changed = true
	}
	if n := len(rec.Clean); n > 0 {
		rec.Clean = slices.DeleteFunc(rec.Clean, func(c cleanupEntry) bool { return c.To == targetID })
		changed = changed || len(rec.Clean) != n
	}
	return changed
}

// AccountTransfer quiesces native on both accounts, stages whitelisted files,
// persists the prepared manifest, installs forward, and atomically records the
// new target snapshot.
func (a *Agent) AccountTransfer(ctx context.Context, native, fromID, toID string) error {
	if !validNativeID(native) {
		return errors.New("agy-acp: invalid native session id")
	}
	if (fromID != "" && !uri.ValidID(fromID)) || (toID != "" && !uri.ValidID(toID)) {
		return errors.New("agy-acp: invalid account id")
	}
	if fromID == toID {
		return nil
	}
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed || a.dir == "" {
		return errors.New("agy-acp: agent is closed")
	}

	xlock, err := pollLock(ctx, transferLockTimeout, errTransferBusy, a.tryLockTransfer)
	if err != nil {
		return err
	}
	defer func() { _ = xlock.Close() }()

	// Recover only this session so one broken session never blocks others.
	if err := a.recoverSessionLocked(ctx, native); err != nil {
		return err
	}

	ids := []string{fromID, toID}
	slices.Sort(ids)
	var locks []*os.File
	defer func() {
		for i := len(locks) - 1; i >= 0; i-- {
			releaseAccount(locks[i])
		}
	}()
	for _, id := range ids {
		if id == "" {
			continue
		}
		lock, err := a.lockAccountDirRead(ctx, id)
		if err != nil {
			return err
		}
		locks = append(locks, lock)
	}

	if ok, _ := a.checkSessionOwner(native, fromID); !ok {
		return errors.New("agy-acp: session does not belong to source account")
	}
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
	return a.transferSessionLocked(ctx, native, fromID, toID, srcDir, dstDir)
}

// AccountTransferFinish updates ownership/pending state and cleans the exact
// stage directory recorded for this session.
func (a *Agent) AccountTransferFinish(ctx context.Context, native, fromID, toID string, commit bool) error {
	if !validNativeID(native) {
		return errors.New("agy-acp: invalid native session id")
	}
	if fromID == toID {
		return nil
	}
	xlock, err := pollLock(ctx, transferLockTimeout, errTransferBusy, a.tryLockTransfer)
	if err != nil {
		return err
	}
	defer func() { _ = xlock.Close() }()

	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return err
	}
	rec, ok, err := readTransferRecord(recPath)
	if err != nil || !ok {
		return err
	}
	changed := a.retryCleanups(rec)
	if rec.Pending != nil && rec.Pending.From == fromID && rec.Pending.To == toID {
		if commit {
			rec.Owner = toID
		}
		rec.Pending, changed = nil, true
	}
	if rec.Active != nil && rec.Active.From == fromID && rec.Active.To == toID && rec.Active.State == stateCleaning {
		if err := a.phaseHook(stateCleaning, rec.Active.Op); err != nil {
			if changed {
				_ = writeTransferRecord(recPath, rec)
			}
			return err
		}
		a.finishCleanup(rec)
		changed = true
	}
	if changed {
		return writeTransferRecord(recPath, rec)
	}
	return nil
}

// lockAccountDirRead takes LOCK_SH on accounts/<id> without touching tokens.
func (a *Agent) lockAccountDirRead(ctx context.Context, id string) (*os.File, error) {
	if !uri.ValidID(id) || a.dir == "" {
		return nil, errors.New("agy-acp: invalid account directory")
	}
	a.mu.Lock()
	closed, busy := a.closed, a.deleting[id] || a.signing[id] != nil
	var exists bool
	var err error
	if !closed && !busy {
		exists, err = verifyRealDirChain(a.dir, "accounts", id)
	}
	a.mu.Unlock()
	if closed {
		return nil, errors.New("agy-acp: agent is closed")
	}
	if busy {
		return nil, errAccountBusy
	}
	if err != nil {
		return nil, err
	}
	if !exists {
		return nil, fmt.Errorf("agy-acp: account directory not found: %w", os.ErrNotExist)
	}
	dir := filepath.Join(a.dir, "accounts", id)
	return pollLock(ctx, time.Second, errAccountBusy, func() (*os.File, error) {
		return tryAccountLock(dir, syscall.LOCK_SH)
	})
}

func (a *Agent) quiesceSession(ctx context.Context, accountID, native string) error {
	rt := a.defaultRT
	if accountID != "" {
		a.mu.Lock()
		rt = a.accounts[accountID]
		a.mu.Unlock()
	}
	if rt != nil {
		return rt.acp.CloseSession(ctx, native)
	}
	return acpagent.CheckHeldSessionIdle(ctx, a.cfg.Holds, cmp.Or(a.holdKey(accountID), a.dir), accountID, native)
}

func (a *Agent) accountCLIDir(id string, ensure bool) (string, error) {
	if id == "" {
		fi, err := os.Lstat(a.cfg.Home)
		if errors.Is(err, os.ErrNotExist) && ensure {
			if err = os.MkdirAll(a.cfg.Home, 0o700); err == nil {
				fi, err = os.Lstat(a.cfg.Home)
			}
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
		return "", fmt.Errorf("agy-acp: account directory not found: %w", os.ErrNotExist)
	}
	return filepath.Join(a.dir, "accounts", id, "home", ".gemini", "antigravity-cli"), nil
}

func (a *Agent) transferSessionLocked(ctx context.Context, native, fromID, toID, srcDir, dstDir string) error {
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

	dbRel := "conversations/" + native + ".db"
	if _, err := statRealRegular(srcRoot, filepath.FromSlash(dbRel)); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return errors.New("agy-acp: source session database not found")
		}
		return err
	}
	if _, err := srcRoot.Lstat(filepath.FromSlash(dbRel + "-journal")); err == nil {
		return errors.New("agy-acp: session database has an active rollback journal; refusing transfer")
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if _, err := statRealRegular(srcRoot, filepath.FromSlash(dbRel+suf)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return err
	}
	rec, _, err := readTransferRecord(recPath)
	if err != nil {
		return err
	}
	if rec.Owner == "" {
		rec.Owner = fromID
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	op := hex.EncodeToString(rnd[:])
	stageRel := transferStagePrefix + op
	stageAbs := filepath.Join(dstDir, stageRel)

	// Persist stage dir ownership BEFORE Mkdir so a crash during copying can
	// always reclaim this exact directory without prefix scanning.
	rec.Active = &activeTransfer{Op: op, From: fromID, To: toID, StageDir: stageRel, State: stateStaging}
	if err := writeTransferRecord(recPath, rec); err != nil {
		return err
	}
	if err := dstRoot.Mkdir(stageRel, 0o700); err != nil {
		rec.Active = nil
		_ = writeTransferRecord(recPath, rec)
		return err
	}
	prepared := false
	defer func() {
		if !prepared && rec.Active != nil && rec.Active.State == stateStaging {
			a.finishCleanup(rec)
			_ = writeTransferRecord(recPath, rec)
		}
	}()
	if err := a.phaseHook(stateStaging, op); err != nil {
		return err
	}

	_, srcSnap, stagedHashes, err := a.scanSession(ctx, srcRoot, native, stageAbs, filepath.Join(stageAbs, ".scratch"))
	_ = os.RemoveAll(filepath.Join(stageAbs, ".scratch"))
	if err != nil {
		return err
	}

	installedSnap := sessionSnapshot{DBHash: srcSnap.DBHash, AnnHash: srcSnap.AnnHash, BrainFiles: maps.Clone(srcSnap.BrainFiles)}
	hasDst, dstSnap, dstRawHashes, err := a.scanSession(ctx, dstRoot, native, "", filepath.Join(stageAbs, ".inspect"))
	_ = os.RemoveAll(filepath.Join(stageAbs, ".inspect"))
	if err != nil {
		return err
	}
	if a.onAfterTargetScan != nil {
		if err := a.onAfterTargetScan(native); err != nil {
			return err
		}
	}
	if hasDst && (!targetMatchesRecorded(dstSnap, srcSnap) || len(dstSnap.BrainFiles) != len(srcSnap.BrainFiles)) {
		prev, known := rec.Accounts[toID]
		if !known {
			return errors.New("agy-acp: target account already has conflicting files for this session")
		}
		if !targetMatchesRecorded(dstSnap, prev) {
			return errors.New("agy-acp: target account files were modified since last transfer; refusing to overwrite")
		}
		for sub, h := range dstSnap.BrainFiles {
			if _, inSrc := installedSnap.BrainFiles[sub]; !inSrc {
				if installedSnap.BrainFiles == nil {
					installedSnap.BrainFiles = map[string]string{}
				}
				installedSnap.BrainFiles[sub] = h
			}
		}
		if dstSnap.AnnHash != "" && installedSnap.AnnHash == "" {
			installedSnap.AnnHash = dstSnap.AnnHash
		}
	}

	files, err := buildTransferFiles(native, stagedHashes, dstRawHashes)
	if err != nil {
		return err
	}

	// Decision point: persist prepared manifest once; recovery now only rolls forward.
	rec.Owner = fromID
	rec.Pending = &pendingTransfer{From: fromID, To: toID}
	rec.Accounts[fromID] = sessionSnapshot{DBHash: srcSnap.DBHash, AnnHash: srcSnap.AnnHash, BrainFiles: maps.Clone(srcSnap.BrainFiles)}
	rec.Active = &activeTransfer{
		Op: op, From: fromID, To: toID, StageDir: stageRel,
		State: statePrepared, Files: files, ToSnap: &installedSnap,
	}
	if err := writeTransferRecord(recPath, rec); err != nil {
		return err
	}
	prepared = true
	if err := a.phaseHook(statePrepared, op); err != nil {
		return err
	}
	return a.applyPreparedLocked(dstRoot, dstDir, native, recPath, rec)
}

func statAndHashOptional(root *os.Root, rel string) (bool, string, error) {
	fsRel := filepath.FromSlash(rel)
	if _, err := statRealRegular(root, fsRel); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, "", nil
		}
		return false, "", err
	}
	h, err := hashPath(root, fsRel, maxBytesForRel(rel), false)
	if err != nil {
		return false, "", err
	}
	return true, h, nil
}

// scanSession walks the whitelisted per-session files under root. When stageAbs
// is non-empty, files are copied into stageAbs and rawHashes holds the staged
// file digests; otherwise root is scanned read-only (never opening the live DB
// directly) and rawHashes holds the live file digests from that exact scan.
func (a *Agent) scanSession(ctx context.Context, root *os.Root, native, stageAbs, scratchDir string) (exists bool, snap sessionSnapshot, rawHashes map[string]string, err error) {
	rawHashes = map[string]string{}
	dbRel := "conversations/" + native + ".db"
	dstDB := filepath.Join(scratchDir, "dst.db")
	if stageAbs != "" {
		dstDB = filepath.Join(stageAbs, "conversations", native+".db")
	}
	dbExists, dbBefore, walExists, walBefore, err := a.snapshotSessionDB(ctx, root, native, dstDB, filepath.Join(scratchDir, "wal"), stageAbs == "")
	if err != nil {
		return false, snap, nil, err
	}
	if dbExists {
		exists = true
		if snap.DBHash, err = hashPath(nil, dstDB, 0, true); err != nil {
			return false, snap, nil, err
		}
		if stageAbs != "" {
			if rawHashes[dbRel], err = hashPath(nil, dstDB, 0, false); err != nil {
				return false, snap, nil, err
			}
		} else {
			rawHashes[dbRel] = dbBefore
		}
	}
	if stageAbs == "" {
		if walExists {
			exists = true
			rawHashes[dbRel+"-wal"] = walBefore
		}
		shmExists, shmHash, err := statAndHashOptional(root, dbRel+"-shm")
		if err != nil {
			return false, snap, nil, err
		}
		if shmExists {
			exists = true
			rawHashes[dbRel+"-shm"] = shmHash
		}
	}

	brainRel := filepath.Join("brain", native)
	if fi, err := root.Lstat(brainRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false, snap, nil, errors.New("agy-acp: session brain path is not a real directory")
		}
		exists = true
		stageBrain := ""
		if stageAbs != "" {
			stageBrain = filepath.Join(stageAbs, brainRel)
			if err := os.MkdirAll(stageBrain, 0o700); err != nil {
				return false, snap, nil, err
			}
		}
		if snap.BrainFiles, err = walkBrainTree(root, native, brainRel, stageBrain); err != nil {
			return false, snap, nil, err
		}
		for sub, h := range snap.BrainFiles {
			rawHashes["brain/"+native+"/"+sub] = h
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, nil, err
	}

	annRel := "annotations/" + native + ".pbtxt"
	if fi, err := statRealRegular(root, filepath.FromSlash(annRel)); err == nil {
		exists = true
		if fi.Size() > maxAnnotationBytes {
			return false, snap, nil, errors.New("agy-acp: annotations file exceeds size limit")
		}
		if stageAbs != "" {
			if err := os.Mkdir(filepath.Join(stageAbs, "annotations"), 0o700); err != nil {
				return false, snap, nil, err
			}
			if snap.AnnHash, err = copyFileTo(root, filepath.FromSlash(annRel), filepath.Join(stageAbs, filepath.FromSlash(annRel)), maxAnnotationBytes); err != nil {
				return false, snap, nil, err
			}
		} else if snap.AnnHash, err = hashPath(root, filepath.FromSlash(annRel), maxAnnotationBytes, false); err != nil {
			return false, snap, nil, err
		}
		rawHashes[annRel] = snap.AnnHash
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, nil, err
	}
	return exists, snap, rawHashes, nil
}

// buildTransferFiles constructs the manifest purely from the conflict-checked
// target scan (no second disk read). SQLite sidecars are always recorded and
// ordered before the main database so stale WAL/SHM files are verified even
// when originally absent and removed before replacing the main DB.
func buildTransferFiles(native string, stagedHashes, dstRawHashes map[string]string) ([]transferFile, error) {
	keys := slices.Collect(maps.Keys(stagedHashes))
	rank := func(rel string) int {
		if strings.HasPrefix(rel, "conversations/") {
			return 0
		}
		if strings.HasPrefix(rel, "brain/") {
			return 1
		}
		return 2
	}
	slices.SortFunc(keys, func(a, b string) int {
		return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a, b))
	})
	files := make([]transferFile, 0, len(keys)+2)
	add := func(rel, afterHash string) error {
		if !validTransferRel(native, rel) {
			return fmt.Errorf("agy-acp: invalid transfer path %q", rel)
		}
		tf := transferFile{Rel: rel, AfterHash: afterHash}
		if h, ok := dstRawHashes[rel]; ok {
			tf.ExistedBefore, tf.BeforeHash = true, h
		}
		files = append(files, tf)
		return nil
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if err := add("conversations/"+native+".db"+suf, ""); err != nil {
			return nil, err
		}
	}
	for _, rel := range keys {
		if err := add(rel, stagedHashes[rel]); err != nil {
			return nil, err
		}
	}
	return files, nil
}

type transferAction uint8

const (
	actionSkip transferAction = iota
	actionRemove
	actionInstall
)

func checkNoTargetJournal(dstRoot *os.Root, native string) error {
	rel := "conversations/" + native + ".db-journal"
	_, err := dstRoot.Lstat(filepath.FromSlash(rel))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		return fmt.Errorf("agy-acp: recovery conflict on %s: target rollback journal present; both copies preserved", rel)
	}
	return fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", rel, err)
}

type sidecarStamp struct {
	walExists bool
	walDev    int64
	walIno    uint64
	walSize   int64
	walMod    time.Time
	walHdrLen int
	walHdr    [32]byte
	shmExists bool
	shmDev    int64
	shmIno    uint64
	shmSize   int64
	shmMod    time.Time
	shmHash   string
}

func (s sidecarStamp) equal(o sidecarStamp) bool {
	return s.walExists == o.walExists && s.walDev == o.walDev && s.walIno == o.walIno &&
		s.walSize == o.walSize && s.walMod.Equal(o.walMod) &&
		s.walHdrLen == o.walHdrLen && s.walHdr == o.walHdr &&
		s.shmExists == o.shmExists && s.shmDev == o.shmDev && s.shmIno == o.shmIno &&
		s.shmSize == o.shmSize && s.shmMod.Equal(o.shmMod) && s.shmHash == o.shmHash
}

func readSidecarStamp(dstRoot *os.Root, native string) (sidecarStamp, error) {
	var st sidecarStamp
	walRel := "conversations/" + native + ".db-wal"
	if fi, err := statRealRegular(dstRoot, filepath.FromSlash(walRel)); err == nil {
		st.walExists, st.walSize, st.walMod = true, fi.Size(), fi.ModTime()
		if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
			st.walDev, st.walIno = int64(sys.Dev), sys.Ino
		}
		f, err := dstRoot.Open(filepath.FromSlash(walRel))
		if err != nil {
			return st, fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", walRel, err)
		}
		n, rerr := io.ReadFull(f, st.walHdr[:])
		_ = f.Close()
		if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return st, fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", walRel, rerr)
		}
		st.walHdrLen = n
	} else if !errors.Is(err, os.ErrNotExist) {
		return st, fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", walRel, err)
	}

	shmRel := "conversations/" + native + ".db-shm"
	if fi, err := statRealRegular(dstRoot, filepath.FromSlash(shmRel)); err == nil {
		st.shmExists, st.shmSize, st.shmMod = true, fi.Size(), fi.ModTime()
		if sys, ok := fi.Sys().(*syscall.Stat_t); ok {
			st.shmDev, st.shmIno = int64(sys.Dev), sys.Ino
		}
		h, err := hashPath(dstRoot, filepath.FromSlash(shmRel), 0, false)
		if err != nil {
			return st, fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", shmRel, err)
		}
		st.shmHash = h
	} else if !errors.Is(err, os.ErrNotExist) {
		return st, fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", shmRel, err)
	}
	return st, nil
}

func checkFileAction(dstRoot *os.Root, native string, f transferFile, readHook func(int64) error) (transferAction, error) {
	if !validTransferRel(native, f.Rel) {
		return actionSkip, fmt.Errorf("agy-acp: invalid transfer file %q in session %s", f.Rel, native)
	}
	fsRel := filepath.FromSlash(f.Rel)
	exists := false
	var curHash string
	if _, err := statRealRegular(dstRoot, fsRel); err == nil {
		exists = true
		if curHash, err = hashPathWithHook(dstRoot, fsRel, maxBytesForRel(f.Rel), false, readHook); err != nil {
			return actionSkip, fmt.Errorf("agy-acp: reading target %s: %w", f.Rel, err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return actionSkip, fmt.Errorf("agy-acp: recovery conflict on %s: %w (both copies preserved)", f.Rel, err)
	}
	if f.AfterHash == "" {
		if !exists {
			return actionSkip, nil
		}
		if !f.ExistedBefore || curHash != f.BeforeHash {
			return actionSkip, fmt.Errorf("agy-acp: recovery conflict on %s: target file changed externally; both copies preserved", f.Rel)
		}
		return actionRemove, nil
	}
	if exists && curHash == f.AfterHash {
		return actionSkip, nil
	}
	if (!f.ExistedBefore && exists) || (f.ExistedBefore && (!exists || curHash != f.BeforeHash)) {
		return actionSkip, fmt.Errorf("agy-acp: recovery conflict on %s: target file changed externally; both copies preserved", f.Rel)
	}
	return actionInstall, nil
}

func dbRecheckRank(rel string) int {
	switch {
	case strings.HasSuffix(rel, ".db"):
		return 0
	case strings.HasSuffix(rel, "-shm"):
		return 1
	default:
		return 2
	}
}

// applyPreparedLocked verifies every manifest entry against the live target
// before mutating anything, then re-verifies the SQLite group as a unit
// (main DB, -shm, then -wal, with a lightweight WAL/SHM stamp check around the
// final -wal read) right before its first mutation and each regular file right
// before its rename. Skipped entries are re-confirmed before the target
// snapshot and stateCleaning are atomically committed.
func (a *Agent) applyPreparedLocked(dstRoot *os.Root, dstDir, native, recPath string, rec *transferRecord) error {
	op := rec.Active
	if op == nil || op.State != statePrepared || op.ToSnap == nil {
		return errors.New("agy-acp: transfer record is missing prepared manifest")
	}
	if err := checkNoTargetJournal(dstRoot, native); err != nil {
		return err
	}
	actions := make([]transferAction, len(op.Files))
	preSkipped := make([]bool, len(op.Files))
	for i, f := range op.Files {
		act, err := checkFileAction(dstRoot, native, f, nil)
		if err != nil {
			return err
		}
		actions[i] = act
		preSkipped[i] = act == actionSkip
	}
	if a.onAfterPrecheck != nil {
		if err := a.onAfterPrecheck(native); err != nil {
			return err
		}
	}

	touched := map[string]bool{}
	dbGroupRechecked := false
	for i, f := range op.Files {
		if actions[i] == actionSkip {
			continue
		}
		if strings.HasPrefix(f.Rel, "conversations/") {
			if !dbGroupRechecked {
				if err := checkNoTargetJournal(dstRoot, native); err != nil {
					return err
				}
				var dbIdx []int
				for j, g := range op.Files {
					if strings.HasPrefix(g.Rel, "conversations/") {
						dbIdx = append(dbIdx, j)
					}
				}
				// Hash the slow main DB first, then -shm, then -wal last so a
				// WAL write during the DB hash is caught immediately before removal.
				slices.SortFunc(dbIdx, func(x, y int) int {
					return cmp.Compare(dbRecheckRank(op.Files[x].Rel), dbRecheckRank(op.Files[y].Rel))
				})
				var beforeStamp sidecarStamp
				var haveStamp bool
				for _, j := range dbIdx {
					g := op.Files[j]
					var readHook func(int64) error
					if strings.HasSuffix(g.Rel, "-wal") {
						var err error
						if beforeStamp, err = readSidecarStamp(dstRoot, native); err != nil {
							return err
						}
						haveStamp = true
						readHook = a.onWALHashRead
					}
					act, err := checkFileAction(dstRoot, native, g, readHook)
					if err != nil {
						return err
					}
					if act != actions[j] {
						return fmt.Errorf("agy-acp: recovery conflict on %s: target file changed externally; both copies preserved", g.Rel)
					}
					if a.onAfterDBGroupCheckFile != nil {
						if err := a.onAfterDBGroupCheckFile(g.Rel); err != nil {
							return err
						}
					}
				}
				if err := checkNoTargetJournal(dstRoot, native); err != nil {
					return err
				}
				if haveStamp {
					afterStamp, err := readSidecarStamp(dstRoot, native)
					if err != nil {
						return err
					}
					if !beforeStamp.equal(afterStamp) {
						return fmt.Errorf("agy-acp: recovery conflict on conversations/%s.db-wal: target WAL or SHM changed during re-check; both copies preserved", native)
					}
				}
				dbGroupRechecked = true
			}
		} else {
			act, err := checkFileAction(dstRoot, native, f, nil)
			if err != nil {
				return err
			}
			if act != actions[i] {
				return fmt.Errorf("agy-acp: recovery conflict on %s: target file changed externally; both copies preserved", f.Rel)
			}
		}
		fsRel := filepath.FromSlash(f.Rel)
		switch actions[i] {
		case actionRemove:
			if err := dstRoot.Remove(fsRel); err != nil {
				return err
			}
			touched[filepath.Dir(fsRel)] = true
		case actionInstall:
			parent := filepath.Dir(fsRel)
			if err := ensureRootDirChain(dstRoot, parent); err != nil {
				return err
			}
			if err := dstRoot.Rename(filepath.Join(op.StageDir, fsRel), fsRel); err != nil {
				return fmt.Errorf("agy-acp: installing %s: %w", f.Rel, err)
			}
			touched[parent] = true
		}
		if a.onAfterInstallFile != nil {
			if err := a.onAfterInstallFile(f.Rel); err != nil {
				return err
			}
		}
	}
	for dir := range touched {
		_ = fsyncDir(filepath.Join(dstDir, dir))
	}
	// Re-confirm entries skipped during pre-check are still in their expected
	// final state before recording the new target snapshot.
	for i, f := range op.Files {
		if !preSkipped[i] {
			continue
		}
		act, err := checkFileAction(dstRoot, native, f, nil)
		if err != nil {
			return err
		}
		if act != actionSkip {
			return fmt.Errorf("agy-acp: recovery conflict on %s: target file changed externally; both copies preserved", f.Rel)
		}
	}
	if a.onBeforeCommitRecord != nil {
		if err := a.onBeforeCommitRecord(native); err != nil {
			return err
		}
	}
	rec.Accounts[op.To] = *op.ToSnap
	rec.Active = &activeTransfer{Op: op.Op, From: op.From, To: op.To, StageDir: op.StageDir, State: stateCleaning}
	return writeTransferRecord(recPath, rec)
}

func (a *Agent) recoverSessionLocked(ctx context.Context, native string) error {
	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return err
	}
	rec, ok, err := readTransferRecord(recPath)
	if err != nil || !ok {
		return err
	}
	cleaned := a.retryCleanups(rec)
	if rec.Active == nil {
		if cleaned {
			_ = writeTransferRecord(recPath, rec)
		}
		return nil
	}
	op := rec.Active
	if (op.To != "" && !uri.ValidID(op.To)) || !validStageDir(op.Op, op.StageDir) {
		return fmt.Errorf("agy-acp: corrupt transfer record for session %s", native)
	}
	if op.To != "" {
		lock, err := a.lockAccountDirRead(ctx, op.To)
		if errors.Is(err, os.ErrNotExist) {
			pruneDeletedTarget(rec, op.To)
			return writeTransferRecord(recPath, rec)
		}
		if err != nil {
			return err
		}
		defer releaseAccount(lock)
	}
	switch op.State {
	case stateStaging, stateCleaning:
		a.finishCleanup(rec)
		return writeTransferRecord(recPath, rec)
	case statePrepared:
		dstDir, err := a.accountCLIDir(op.To, false)
		if errors.Is(err, os.ErrNotExist) && op.To != "" {
			pruneDeletedTarget(rec, op.To)
			return writeTransferRecord(recPath, rec)
		}
		if err != nil {
			return err
		}
		dstRoot, err := os.OpenRoot(dstDir)
		if err != nil {
			return err
		}
		defer func() { _ = dstRoot.Close() }()
		if err := a.applyPreparedLocked(dstRoot, dstDir, native, recPath, rec); err != nil {
			return err
		}
		a.finishCleanup(rec)
		return writeTransferRecord(recPath, rec)
	default:
		return fmt.Errorf("agy-acp: unknown transfer state %q for session %s", op.State, native)
	}
}

func (a *Agent) finishCleanup(rec *transferRecord) {
	if rec.Active == nil {
		return
	}
	entry := cleanupEntry{Op: rec.Active.Op, To: rec.Active.To, StageDir: rec.Active.StageDir}
	rec.Active = nil
	if !a.removeStageDir(entry) {
		rec.Clean = append(rec.Clean, entry)
	}
}

func (a *Agent) retryCleanups(rec *transferRecord) bool {
	before := len(rec.Clean)
	rec.Clean = slices.DeleteFunc(rec.Clean, a.removeStageDir)
	return len(rec.Clean) != before
}

func (a *Agent) removeStageDir(entry cleanupEntry) bool {
	if (entry.To != "" && !uri.ValidID(entry.To)) || !validStageDir(entry.Op, entry.StageDir) {
		return true
	}
	dstDir, err := a.accountCLIDir(entry.To, false)
	if errors.Is(err, os.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return false
	}
	defer func() { _ = dstRoot.Close() }()
	err = dstRoot.RemoveAll(entry.StageDir)
	return err == nil || errors.Is(err, os.ErrNotExist)
}

func openSQLite(path, rawQuery string) (*sql.DB, error) {
	return sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: rawQuery}).String())
}

// snapshotSessionDB snapshots conversations/<native>.db from root into dstPath
// strictly via a private copy in scratchDir, never opening the live database.
// Both source staging and target conflict inspection share this single path.
func (a *Agent) snapshotSessionDB(ctx context.Context, root *os.Root, native, dstPath, scratchDir string, target bool) (dbExists bool, dbHash string, walExists bool, walHash string, err error) {
	dbRel := "conversations/" + native + ".db"
	walRel := dbRel + "-wal"
	journalRel := dbRel + "-journal"

	if _, err := root.Lstat(filepath.FromSlash(journalRel)); err == nil {
		return false, "", false, "", errors.New("agy-acp: session database has an active rollback journal; refusing transfer")
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, "", false, "", err
	}

	dbExists, dbHash, err = statAndHashOptional(root, dbRel)
	if err != nil {
		return false, "", false, "", err
	}
	walExists, walHash, err = statAndHashOptional(root, walRel)
	if err != nil {
		return false, "", false, "", err
	}
	if !dbExists {
		return false, "", walExists, walHash, nil
	}

	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return false, "", false, "", err
	}
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return false, "", false, "", err
	}
	scratchDB := filepath.Join(scratchDir, "session.db")
	copyDBHash, err := copyFileTo(root, filepath.FromSlash(dbRel), scratchDB, 0)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, "", false, "", errors.New("agy-acp: session database changed during transfer; conversation may still be active")
		}
		return false, "", false, "", err
	}
	if a.onAfterDBCopy != nil {
		if err := a.onAfterDBCopy(native, target); err != nil {
			return false, "", false, "", err
		}
	}
	var copyWALHash string
	if walExists {
		if copyWALHash, err = copyFileTo(root, filepath.FromSlash(walRel), scratchDB+"-wal", 0); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return false, "", false, "", errors.New("agy-acp: session database changed during transfer; conversation may still be active")
			}
			return false, "", false, "", err
		}
	}

	if _, err := root.Lstat(filepath.FromSlash(journalRel)); err == nil {
		return false, "", false, "", errors.New("agy-acp: session database changed during transfer; conversation may still be active")
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, "", false, "", err
	}
	dbAfterExists, dbAfterHash, err := statAndHashOptional(root, dbRel)
	if err != nil {
		return false, "", false, "", err
	}
	walAfterExists, walAfterHash, err := statAndHashOptional(root, walRel)
	if err != nil {
		return false, "", false, "", err
	}
	if dbAfterExists != dbExists || dbAfterHash != dbHash || copyDBHash != dbHash ||
		walAfterExists != walExists || walAfterHash != walHash || (walExists && copyWALHash != walHash) {
		return false, "", false, "", errors.New("agy-acp: session database changed during transfer; conversation may still be active")
	}

	tctx, cancel := context.WithTimeout(ctx, sqliteCopyTimeout)
	defer cancel()
	_ = os.Remove(dstPath)
	db, err := openSQLite(scratchDB, "_pragma=busy_timeout(1500)")
	if err != nil {
		return false, "", false, "", err
	}
	if walExists {
		if _, err := db.ExecContext(tctx, "PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
			_ = db.Close()
			return false, "", false, "", fmt.Errorf("agy-acp: replaying session WAL: %w", err)
		}
	}
	_, err = db.ExecContext(tctx, "VACUUM INTO ?", dstPath)
	_ = db.Close()
	if err != nil {
		_ = os.Remove(dstPath)
		return false, "", false, "", fmt.Errorf("agy-acp: copying session database: %w", err)
	}
	vdb, err := openSQLite(dstPath, "mode=ro&_pragma=busy_timeout(1500)")
	if err != nil {
		return false, "", false, "", err
	}
	var check string
	err = vdb.QueryRowContext(tctx, "PRAGMA quick_check").Scan(&check)
	_ = vdb.Close()
	if err != nil {
		return false, "", false, "", fmt.Errorf("agy-acp: verifying session database: %w", err)
	}
	if check != "ok" {
		return false, "", false, "", fmt.Errorf("agy-acp: copied session database failed integrity check: %s", check)
	}
	if err := os.Chmod(dstPath, 0o600); err != nil {
		return false, "", false, "", err
	}
	f, err := os.OpenFile(dstPath, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return false, "", false, "", err
	}
	err = f.Sync()
	_ = f.Close()
	return dbExists, dbHash, walExists, walHash, err
}

func targetMatchesRecorded(cur, recorded sessionSnapshot) bool {
	if cur.DBHash != recorded.DBHash || cur.AnnHash != recorded.AnnHash {
		return false
	}
	for rel, h := range cur.BrainFiles {
		if recorded.BrainFiles[rel] != h {
			return false
		}
	}
	return true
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

func ensureRootDirChain(root *os.Root, rel string) error {
	if rel == "" || rel == "." {
		return nil
	}
	cur := ""
	for _, p := range strings.Split(filepath.ToSlash(rel), "/") {
		if p == "" || p == "." {
			continue
		}
		cur = filepath.Join(cur, p)
		fi, err := root.Lstat(cur)
		if errors.Is(err, os.ErrNotExist) {
			if mkErr := root.Mkdir(cur, 0o700); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				return mkErr
			}
			fi, err = root.Lstat(cur)
		}
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return fmt.Errorf("agy-acp: %s is not a real directory", cur)
		}
	}
	return nil
}

func walkBrainTree(root *os.Root, native, brainRel, dstAbs string) (map[string]string, error) {
	hashes := map[string]string{}
	var totalBytes int64
	var walk func(sub string) error
	walk = func(sub string) error {
		f, err := root.Open(filepath.Join(brainRel, sub))
		if err != nil {
			return err
		}
		entries, err := f.ReadDir(-1)
		_ = f.Close()
		if err != nil {
			return err
		}
		for _, e := range entries {
			childSub := filepath.Join(sub, e.Name())
			childRel := filepath.Join(brainRel, childSub)
			if slashRel := "brain/" + native + "/" + filepath.ToSlash(childSub); !validTransferRel(native, slashRel) {
				return fmt.Errorf("agy-acp: invalid brain path %q", slashRel)
			}
			fi, err := root.Lstat(childRel)
			if err != nil {
				return err
			}
			if fi.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("agy-acp: refusing to follow symlink %s", childRel)
			}
			if fi.IsDir() {
				if dstAbs != "" {
					if err := os.Mkdir(filepath.Join(dstAbs, childSub), 0o700); err != nil {
						return err
					}
				}
				if err := walk(childSub); err != nil {
					return err
				}
				continue
			}
			if !fi.Mode().IsRegular() {
				return fmt.Errorf("agy-acp: refusing to read non-regular file %s", childRel)
			}
			if len(hashes) >= maxBrainFiles {
				return errors.New("agy-acp: session brain directory exceeds file count limit")
			}
			if totalBytes += fi.Size(); totalBytes > maxBrainBytes {
				return errors.New("agy-acp: session brain directory exceeds size limit")
			}
			var h string
			if dstAbs != "" {
				h, err = copyFileTo(root, childRel, filepath.Join(dstAbs, childSub), maxBrainBytes)
			} else {
				h, err = hashPath(root, childRel, maxBrainBytes, false)
			}
			if err != nil {
				return err
			}
			hashes[filepath.ToSlash(childSub)] = h
		}
		return nil
	}
	return hashes, walk("")
}

func openNoFollow(root *os.Root, path string) (*os.File, error) {
	if root != nil {
		return root.Open(path)
	}
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
}

func copyFileTo(srcRoot *os.Root, srcPath, dstAbs string, maxBytes int64) (string, error) {
	in, err := openNoFollow(srcRoot, srcPath)
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dstAbs, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	var r io.Reader = in
	if maxBytes > 0 {
		r = io.LimitReader(in, maxBytes+1)
	}
	n, copyErr := io.Copy(io.MultiWriter(out, h), r)
	err = errors.Join(copyErr, out.Sync(), out.Close())
	if err != nil || (maxBytes > 0 && n > maxBytes) {
		_ = os.Remove(dstAbs)
		return "", cmp.Or(err, errors.New("agy-acp: file exceeds size limit"))
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

type readHookReader struct {
	r    io.Reader
	read int64
	hook func(int64) error
}

func (hr *readHookReader) Read(p []byte) (int, error) {
	n, err := hr.r.Read(p)
	if n > 0 {
		hr.read += int64(n)
		if herr := hr.hook(hr.read); herr != nil {
			return n, herr
		}
	}
	return n, err
}

func hashPath(root *os.Root, path string, maxBytes int64, canonicalSQLite bool) (string, error) {
	return hashPathWithHook(root, path, maxBytes, canonicalSQLite, nil)
}

func hashPathWithHook(root *os.Root, path string, maxBytes int64, canonicalSQLite bool, readHook func(int64) error) (string, error) {
	f, err := openNoFollow(root, path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	var r io.Reader = f
	if readHook != nil {
		r = &readHookReader{r: f, hook: readHook}
	}
	if canonicalSQLite {
		// VACUUM INTO increments SQLite's 4-byte schema_cookie (header bytes
		// 40..43) on each pass; zero it so repeated canonical snapshots match.
		var hdr [100]byte
		n, err := io.ReadFull(r, hdr[:])
		if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
			return "", err
		}
		if n == 100 && string(hdr[:16]) == "SQLite format 3\x00" {
			clear(hdr[40:44])
		}
		_, _ = h.Write(hdr[:n])
	}
	if maxBytes > 0 {
		n, err := io.Copy(h, io.LimitReader(r, maxBytes+1))
		if err != nil {
			return "", err
		}
		if n > maxBytes {
			return "", errors.New("agy-acp: file exceeds size limit")
		}
	} else if _, err := io.Copy(h, r); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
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
