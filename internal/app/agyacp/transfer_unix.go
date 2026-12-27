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
	transferJournalFile = "journal.json"
	transferStagePrefix = ".transfer-"
	transferBackPrefix  = ".transfer-backup-"
	transferLockTimeout = 2 * time.Second
	sqliteCopyTimeout   = 15 * time.Second
	maxBrainFiles       = 10000
	maxBrainBytes       = 512 << 20
	maxAnnotationBytes  = 64 << 20
)

var errTransferBusy = errors.New("agy-acp: account transfer is busy")

type transferPhase string

const (
	phaseStaged     transferPhase = "staged"
	phaseInstalling transferPhase = "installing"
	phaseInstalled  transferPhase = "installed"
	phaseCommitted  transferPhase = "committed"
	phaseCleaning   transferPhase = "cleaning"
)

type transferRecord struct {
	Owner    string                     `json:"owner"`
	Pending  *pendingTransfer           `json:"pending,omitempty"`
	Accounts map[string]sessionSnapshot `json:"accounts,omitempty"`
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
	Op        string         `json:"op"`
	From      string         `json:"from"`
	To        string         `json:"to"`
	Native    string         `json:"native"`
	StageDir  string         `json:"stage_dir"`
	BackupDir string         `json:"backup_dir"`
	Phase     transferPhase  `json:"phase"`
	Files     []transferFile `json:"files"`
}

type cleanupEntry struct {
	To        string `json:"to"`
	StageDir  string `json:"stage_dir,omitempty"`
	BackupDir string `json:"backup_dir,omitempty"`
}

type transferJournal struct {
	Active       *activeTransfer `json:"active,omitempty"`
	PendingClean []cleanupEntry  `json:"pending_clean,omitempty"`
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

func validSingleName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, `/\`) && filepath.Base(name) == name
}

func validTransferRel(native, rel string) bool {
	if !validNativeID(native) || rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) || filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel))) != rel {
		return false
	}
	switch rel {
	case "conversations/" + native + ".db", "conversations/" + native + ".db-wal", "conversations/" + native + ".db-shm", "annotations/" + native + ".pbtxt":
		return true
	}
	prefix := "brain/" + native + "/"
	return strings.HasPrefix(rel, prefix) && len(rel) > len(prefix) && !strings.Contains(rel[len(prefix):], "..")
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

func (a *Agent) lockTransfer(ctx context.Context) (*os.File, error) {
	return pollLock(ctx, transferLockTimeout, errTransferBusy, a.tryLockTransfer)
}

func readJSONFile(path string, dst any) (bool, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, json.Unmarshal(b, dst)
}

func writeJSONFile(path string, v any) error {
	b, err := json.Marshal(v)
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

func (a *Agent) readJournal() (*transferJournal, string, error) {
	path, err := a.transferPath(transferJournalFile)
	if err != nil {
		return nil, "", err
	}
	var j transferJournal
	_, err = readJSONFile(path, &j)
	return &j, path, err
}

func (a *Agent) saveJournal(path string, j *transferJournal) error {
	if j.Active == nil && len(j.PendingClean) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		_ = fsyncDir(filepath.Dir(path))
		return nil
	}
	return writeJSONFile(path, j)
}

func (a *Agent) phaseHook(phase transferPhase, op string) error {
	if a.onTransferPhase != nil {
		return a.onTransferPhase(string(phase), op)
	}
	return nil
}

// checkSessionOwner verifies whether accountID is authorized to run native.
// A foreign/terminal session without a Vandra transcript is always rejected.
func (a *Agent) checkSessionOwner(native, accountID string) (authorized bool, needsSettle bool) {
	recOwner, exists := acpagent.RecordingAccount(acpagent.SavedTranscript(a.dir, native).Path)
	if !exists {
		return false, false
	}
	if validNativeID(native) && a.dir != "" {
		var rec transferRecord
		if ok, err := readJSONFile(filepath.Join(a.dir, transfersDirName, native+".json"), &rec); err == nil && ok {
			if rec.Owner == accountID {
				return true, rec.Pending != nil
			}
			return rec.Pending != nil && rec.Pending.To == accountID, rec.Pending != nil && rec.Pending.To == accountID
		}
	}
	return recOwner == accountID, false
}

// settlePendingOwnership resolves an uncommitted/unfinalized transfer after a
// crash once the Node runs the next turn on winnerID.
func (a *Agent) settlePendingOwnership(ctx context.Context, native, winnerID string) {
	if !validNativeID(native) || a.dir == "" {
		return
	}
	lock, err := a.lockTransfer(ctx)
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return
	}
	var rec transferRecord
	if ok, err := readJSONFile(recPath, &rec); err != nil || !ok || rec.Pending == nil {
		return
	}
	if rec.Pending.To == winnerID {
		rec.Owner = winnerID
		rec.Pending = nil
		_ = writeJSONFile(recPath, &rec)
	} else if rec.Owner == winnerID {
		rec.Pending = nil
		_ = writeJSONFile(recPath, &rec)
	}
}

// recoverActiveTransfer runs once at startup without blocking a live older
// generation. Recovery reads only transfers/journal.json, never dir prefixes.
func (a *Agent) recoverActiveTransfer() {
	if a.dir == "" {
		return
	}
	lock, err := a.tryLockTransfer()
	if err != nil {
		return
	}
	defer func() { _ = lock.Close() }()
	_ = a.recoverActiveTransferLocked(context.Background())
}

// AccountTransfer quiesces native on fromID and toID, copies the whitelisted
// per-session files into toID under the single plugin-wide transfer lock, and
// persists phaseInstalled so AccountTransferFinish can commit and clean.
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

	xlock, err := a.lockTransfer(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = xlock.Close() }()

	if err := a.recoverActiveTransferLocked(ctx); err != nil {
		return err
	}

	// Pure directory locks on accounts/<id> without touching credential files.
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

// AccountTransferFinish records phaseCommitted (when commit=true), updates
// session ownership, and cleans up the exact stage and backup directories.
func (a *Agent) AccountTransferFinish(ctx context.Context, native, fromID, toID string, commit bool) error {
	if !validNativeID(native) {
		return errors.New("agy-acp: invalid native session id")
	}
	if fromID == toID {
		return nil
	}
	xlock, err := a.lockTransfer(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = xlock.Close() }()

	j, jPath, err := a.readJournal()
	if err != nil {
		return err
	}
	a.retryPendingCleanups(j, jPath)

	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return err
	}
	var rec transferRecord
	ok, err := readJSONFile(recPath, &rec)
	if err != nil {
		return err
	}
	matchesActive := j.Active != nil && j.Active.Native == native && j.Active.From == fromID && j.Active.To == toID
	if commit && matchesActive && j.Active.Phase == phaseInstalled {
		j.Active.Phase = phaseCommitted
		if err := a.saveJournal(jPath, j); err != nil {
			return err
		}
		if err := a.phaseHook(phaseCommitted, j.Active.Op); err != nil {
			return err
		}
	}
	if ok && rec.Pending != nil && rec.Pending.From == fromID && rec.Pending.To == toID {
		if commit {
			rec.Owner = toID
		}
		rec.Pending = nil
		if err := writeJSONFile(recPath, &rec); err != nil {
			return err
		}
	}
	if matchesActive {
		a.cleanActiveTransferLocked(j, jPath)
	}
	return nil
}

// lockAccountDirRead takes a shared flock on accounts/<id> without creating,
// linking, reading, or writing any credential file.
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
		return nil, errors.New("agy-acp: account directory not found")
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
	if err != nil || !ok {
		return "", cmp.Or(err, errors.New("agy-acp: account directory not found"))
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
	for _, suf := range []string{"-wal", "-shm"} {
		if _, err := statRealRegular(srcRoot, filepath.FromSlash(dbRel+suf)); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}

	var rnd [8]byte
	if _, err := rand.Read(rnd[:]); err != nil {
		return err
	}
	op := hex.EncodeToString(rnd[:])
	stageRel, backupRel := transferStagePrefix+op, transferBackPrefix+op
	stageAbs := filepath.Join(dstDir, stageRel)
	if err := dstRoot.Mkdir(stageRel, 0o700); err != nil {
		return err
	}
	manifestWritten := false
	defer func() {
		if !manifestWritten {
			_ = os.RemoveAll(stageAbs)
		}
	}()

	if err := os.Mkdir(filepath.Join(stageAbs, "conversations"), 0o700); err != nil {
		return err
	}
	stagedDB := filepath.Join(stageAbs, "conversations", native+".db")
	if err := snapshotSQLite(ctx, filepath.Join(srcDir, filepath.FromSlash(dbRel)), stagedDB, filepath.Join(stageAbs, ".scratch")); err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(stageAbs, ".scratch"))

	dbHash, err := hashFile(stagedDB)
	if err != nil {
		return err
	}
	srcSnap := sessionSnapshot{DBHash: dbHash}
	stagedHashes := map[string]string{dbRel: dbHash}

	brainRel := filepath.Join("brain", native)
	if fi, err := srcRoot.Lstat(brainRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return errors.New("agy-acp: source brain path is not a real directory")
		}
		stageBrain := filepath.Join(stageAbs, brainRel)
		if err := os.MkdirAll(stageBrain, 0o700); err != nil {
			return err
		}
		if srcSnap.BrainFiles, err = walkBrainTree(srcRoot, brainRel, stageBrain); err != nil {
			return err
		}
		for sub, h := range srcSnap.BrainFiles {
			stagedHashes["brain/"+native+"/"+sub] = h
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	annRel := "annotations/" + native + ".pbtxt"
	if fi, err := statRealRegular(srcRoot, filepath.FromSlash(annRel)); err == nil {
		if fi.Size() > maxAnnotationBytes {
			return errors.New("agy-acp: annotations file exceeds size limit")
		}
		if err := os.Mkdir(filepath.Join(stageAbs, "annotations"), 0o700); err != nil {
			return err
		}
		annHash, err := copyRootFile(srcRoot, filepath.FromSlash(annRel), filepath.Join(stageAbs, filepath.FromSlash(annRel)), maxAnnotationBytes)
		if err != nil {
			return err
		}
		srcSnap.AnnHash = annHash
		stagedHashes[annRel] = annHash
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}

	recPath, err := a.transferPath(native + ".json")
	if err != nil {
		return err
	}
	rec := transferRecord{Owner: fromID}
	if _, err := readJSONFile(recPath, &rec); err != nil {
		return err
	}
	if rec.Accounts == nil {
		rec.Accounts = map[string]sessionSnapshot{}
	}

	installedSnap := sessionSnapshot{DBHash: srcSnap.DBHash, AnnHash: srcSnap.AnnHash, BrainFiles: maps.Clone(srcSnap.BrainFiles)}
	hasDst, dstSnap, err := inspectTargetSession(ctx, dstRoot, dstDir, native, filepath.Join(stageAbs, ".inspect"))
	_ = os.RemoveAll(filepath.Join(stageAbs, ".inspect"))
	if err != nil {
		return err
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

	files, err := buildTransferFiles(dstRoot, native, stagedHashes)
	if err != nil {
		return err
	}
	j, jPath, err := a.readJournal()
	if err != nil {
		return err
	}
	active := &activeTransfer{
		Op: op, From: fromID, To: toID, Native: native,
		StageDir: stageRel, BackupDir: backupRel, Phase: phaseStaged, Files: files,
	}
	j.Active = active
	if err := a.saveJournal(jPath, j); err != nil {
		return err
	}
	manifestWritten = true
	if err := a.phaseHook(phaseStaged, op); err != nil {
		_ = a.undoActiveTransferLocked(j, jPath)
		return err
	}

	// Persist pending provenance and installing phase BEFORE moving any target file.
	rec.Owner = fromID
	rec.Pending = &pendingTransfer{From: fromID, To: toID}
	rec.Accounts[fromID] = sessionSnapshot{DBHash: srcSnap.DBHash, AnnHash: srcSnap.AnnHash, BrainFiles: maps.Clone(srcSnap.BrainFiles)}
	if err := writeJSONFile(recPath, &rec); err != nil {
		_ = a.undoActiveTransferLocked(j, jPath)
		return err
	}
	active.Phase = phaseInstalling
	if err := a.saveJournal(jPath, j); err != nil {
		_ = a.undoActiveTransferLocked(j, jPath)
		return err
	}
	if err := a.phaseHook(phaseInstalling, op); err != nil {
		_ = a.undoActiveTransferLocked(j, jPath)
		return err
	}

	if err := a.installManifestFiles(dstRoot, dstDir, active); err != nil {
		if undoErr := a.undoActiveTransferLocked(j, jPath); undoErr != nil {
			return fmt.Errorf("%w (rollback failed: %v)", err, undoErr)
		}
		return err
	}

	rec.Accounts[toID] = installedSnap
	if err := writeJSONFile(recPath, &rec); err != nil {
		return err
	}
	active.Phase = phaseInstalled
	if err := a.saveJournal(jPath, j); err != nil {
		return err
	}
	return a.phaseHook(phaseInstalled, op)
}

func buildTransferFiles(dstRoot *os.Root, native string, stagedHashes map[string]string) ([]transferFile, error) {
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
		fsRel := filepath.FromSlash(rel)
		tf := transferFile{Rel: rel, AfterHash: afterHash}
		if _, err := statRealRegular(dstRoot, fsRel); err == nil {
			h, herr := hashRootFile(dstRoot, fsRel, maxBrainBytes)
			if herr != nil {
				return herr
			}
			tf.ExistedBefore, tf.BeforeHash = true, h
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		} else if afterHash == "" {
			return nil
		}
		files = append(files, tf)
		return nil
	}
	for _, rel := range keys {
		if err := add(rel, stagedHashes[rel]); err != nil {
			return nil, err
		}
	}
	for _, suf := range []string{"-wal", "-shm"} {
		if err := add("conversations/"+native+".db"+suf, ""); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (a *Agent) installManifestFiles(dstRoot *os.Root, dstDir string, op *activeTransfer) error {
	backupCreated := false
	for _, f := range op.Files {
		if !f.ExistedBefore {
			continue
		}
		if !backupCreated {
			if err := dstRoot.Mkdir(op.BackupDir, 0o700); err != nil {
				return err
			}
			backupCreated = true
		}
		dstBack := filepath.Join(op.BackupDir, filepath.FromSlash(f.Rel))
		if err := ensureRootDirChain(dstRoot, filepath.Dir(dstBack)); err != nil {
			return err
		}
		if err := dstRoot.Rename(filepath.FromSlash(f.Rel), dstBack); err != nil {
			return err
		}
	}
	touched := map[string]bool{}
	for _, f := range op.Files {
		if f.AfterHash == "" {
			continue
		}
		fsRel := filepath.FromSlash(f.Rel)
		parent := filepath.Dir(fsRel)
		if err := ensureRootDirChain(dstRoot, parent); err != nil {
			return err
		}
		if err := dstRoot.Rename(filepath.Join(op.StageDir, fsRel), fsRel); err != nil {
			return err
		}
		touched[parent] = true
		if a.onAfterInstallFile != nil {
			if err := a.onAfterInstallFile(f.Rel); err != nil {
				return err
			}
		}
	}
	for dir := range touched {
		_ = fsyncDir(filepath.Join(dstDir, dir))
	}
	return nil
}

func (a *Agent) recoverActiveTransferLocked(ctx context.Context) error {
	j, jPath, err := a.readJournal()
	if err != nil {
		return err
	}
	a.retryPendingCleanups(j, jPath)
	if j.Active == nil {
		return nil
	}
	op := j.Active
	if !validNativeID(op.Native) || (op.To != "" && !uri.ValidID(op.To)) || !validSingleName(op.StageDir) || !validSingleName(op.BackupDir) {
		return errors.New("agy-acp: corrupt transfer journal")
	}
	for _, f := range op.Files {
		if !validTransferRel(op.Native, f.Rel) {
			return errors.New("agy-acp: corrupt transfer file entry in journal")
		}
	}
	if op.To != "" {
		lock, err := a.lockAccountDirRead(ctx, op.To)
		if err != nil {
			return err
		}
		defer releaseAccount(lock)
	}
	switch op.Phase {
	case phaseStaged, phaseInstalling:
		return a.undoActiveTransferLocked(j, jPath)
	case phaseInstalled, phaseCommitted, phaseCleaning:
		// Never overwrite installed/committed target files with old backups.
		a.cleanActiveTransferLocked(j, jPath)
		return nil
	default:
		return fmt.Errorf("agy-acp: unknown transfer phase %q", op.Phase)
	}
}

func (a *Agent) undoActiveTransferLocked(j *transferJournal, jPath string) error {
	op := j.Active
	if op == nil {
		return nil
	}
	dstDir, err := a.accountCLIDir(op.To, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			j.Active = nil
			return a.saveJournal(jPath, j)
		}
		return err
	}
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return err
	}
	defer func() { _ = dstRoot.Close() }()

	if op.Phase == phaseInstalling {
		for _, f := range op.Files {
			fsRel := filepath.FromSlash(f.Rel)
			backRel := filepath.Join(op.BackupDir, fsRel)
			if f.ExistedBefore {
				if _, err := dstRoot.Lstat(backRel); errors.Is(err, os.ErrNotExist) {
					continue
				} else if err != nil {
					return err
				}
				if err := dstRoot.Remove(fsRel); err != nil && !errors.Is(err, os.ErrNotExist) {
					return err
				}
				if err := ensureRootDirChain(dstRoot, filepath.Dir(fsRel)); err != nil {
					return err
				}
				if err := dstRoot.Rename(backRel, fsRel); err != nil {
					return err
				}
			} else if f.AfterHash != "" {
				if _, err := statRealRegular(dstRoot, fsRel); err == nil {
					h, herr := hashRootFile(dstRoot, fsRel, maxBrainBytes)
					if herr != nil {
						return herr
					}
					if h == f.AfterHash {
						if err := dstRoot.Remove(fsRel); err != nil {
							return err
						}
					}
				} else if !errors.Is(err, os.ErrNotExist) {
					return err
				}
			}
		}
		for _, f := range op.Files {
			if f.ExistedBefore || !strings.HasPrefix(f.Rel, "brain/"+op.Native+"/") {
				continue
			}
			for cur := filepath.Dir(filepath.FromSlash(f.Rel)); cur != "." && cur != "brain"; cur = filepath.Dir(cur) {
				_ = dstRoot.Remove(cur)
			}
		}
	}

	if recPath, err := a.transferPath(op.Native + ".json"); err == nil {
		var rec transferRecord
		if ok, err := readJSONFile(recPath, &rec); err == nil && ok && rec.Pending != nil && rec.Pending.From == op.From && rec.Pending.To == op.To {
			rec.Pending = nil
			_ = writeJSONFile(recPath, &rec)
		}
	}
	a.cleanActiveTransferLocked(j, jPath)
	return nil
}

func (a *Agent) cleanActiveTransferLocked(j *transferJournal, jPath string) {
	op := j.Active
	if op == nil {
		return
	}
	if op.Phase != phaseCleaning {
		op.Phase = phaseCleaning
		_ = a.saveJournal(jPath, j)
	}
	_ = a.phaseHook(phaseCleaning, op.Op)
	rem := a.removeExactTransferDirs(cleanupEntry{To: op.To, StageDir: op.StageDir, BackupDir: op.BackupDir})
	j.Active = nil
	if rem.StageDir != "" || rem.BackupDir != "" {
		j.PendingClean = append(j.PendingClean, rem)
	}
	_ = a.saveJournal(jPath, j)
}

func (a *Agent) retryPendingCleanups(j *transferJournal, jPath string) {
	if len(j.PendingClean) == 0 {
		return
	}
	var kept []cleanupEntry
	changed := false
	for _, entry := range j.PendingClean {
		rem := a.removeExactTransferDirs(entry)
		if rem.StageDir != "" || rem.BackupDir != "" {
			kept = append(kept, rem)
		}
		if rem != entry {
			changed = true
		}
	}
	if changed {
		j.PendingClean = kept
		_ = a.saveJournal(jPath, j)
	}
}

func (a *Agent) removeExactTransferDirs(entry cleanupEntry) cleanupEntry {
	if entry.To != "" && !uri.ValidID(entry.To) {
		return cleanupEntry{}
	}
	dstDir, err := a.accountCLIDir(entry.To, false)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return cleanupEntry{}
		}
		return entry
	}
	dstRoot, err := os.OpenRoot(dstDir)
	if err != nil {
		return entry
	}
	defer func() { _ = dstRoot.Close() }()
	out := cleanupEntry{To: entry.To}
	for _, pair := range []struct {
		name string
		dst  *string
	}{{entry.StageDir, &out.StageDir}, {entry.BackupDir, &out.BackupDir}} {
		if validSingleName(pair.name) {
			if err := dstRoot.RemoveAll(pair.name); err != nil && !errors.Is(err, os.ErrNotExist) {
				*pair.dst = pair.name
			}
		}
	}
	return out
}

func snapshotSQLite(ctx context.Context, srcPath, dstPath, scratchDir string) error {
	tctx, cancel := context.WithTimeout(ctx, sqliteCopyTimeout)
	defer cancel()
	// Replay in a private scratch copy when -wal exists without -shm so
	// read-only open never creates -shm in the writable source directory.
	_, walErr := os.Lstat(srcPath + "-wal")
	_, shmErr := os.Lstat(srcPath + "-shm")
	if walErr == nil && errors.Is(shmErr, os.ErrNotExist) {
		if err := snapshotSQLiteViaScratch(tctx, srcPath, srcPath+"-wal", dstPath, scratchDir); err != nil {
			return err
		}
	} else {
		_ = os.Remove(dstPath)
		db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: srcPath, RawQuery: "mode=ro&_pragma=busy_timeout(1500)"}).String())
		if err != nil {
			return err
		}
		_, err = db.ExecContext(tctx, "VACUUM INTO ?", dstPath)
		_ = db.Close()
		if err != nil {
			_ = os.Remove(dstPath)
			return fmt.Errorf("agy-acp: copying session database: %w", err)
		}
	}
	return verifyStagedSQLite(tctx, dstPath)
}

func snapshotSQLiteViaScratch(ctx context.Context, srcPath, walPath, dstPath, scratchDir string) error {
	beforeDB, err1 := os.Lstat(srcPath)
	beforeWAL, err2 := os.Lstat(walPath)
	if err1 != nil || !beforeDB.Mode().IsRegular() || err2 != nil || !beforeWAL.Mode().IsRegular() {
		return errors.New("agy-acp: source session database or WAL is not a regular file")
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		return err
	}
	scratchDB := filepath.Join(scratchDir, "session.db")
	if err := errors.Join(copyPlainFile(srcPath, scratchDB), copyPlainFile(walPath, scratchDB+"-wal")); err != nil {
		return err
	}
	afterDB, err1 := os.Lstat(srcPath)
	afterWAL, err2 := os.Lstat(walPath)
	if err1 != nil || err2 != nil || afterDB.Size() != beforeDB.Size() || !afterDB.ModTime().Equal(beforeDB.ModTime()) ||
		afterWAL.Size() != beforeWAL.Size() || !afterWAL.ModTime().Equal(beforeWAL.ModTime()) {
		return errors.New("agy-acp: source session database changed during transfer")
	}
	_ = os.Remove(dstPath)
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: scratchDB, RawQuery: "_pragma=busy_timeout(1500)"}).String())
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
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&_pragma=busy_timeout(1500)"}).String())
	if err != nil {
		return err
	}
	var check string
	err = db.QueryRowContext(ctx, "PRAGMA quick_check").Scan(&check)
	_ = db.Close()
	if err != nil {
		return fmt.Errorf("agy-acp: verifying session database: %w", err)
	}
	if check != "ok" {
		return fmt.Errorf("agy-acp: copied session database failed integrity check: %s", check)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	err = f.Sync()
	_ = f.Close()
	return err
}

// inspectTargetSession computes a canonical snapshot of target's session files.
// Always hashes target SQLite via read-only VACUUM INTO so WAL and checkpointed
// non-WAL states match identically across round-trips.
func inspectTargetSession(ctx context.Context, dstRoot *os.Root, dstDir, native, scratchDir string) (exists bool, snap sessionSnapshot, err error) {
	dbRel := filepath.Join("conversations", native+".db")
	if _, err := statRealRegular(dstRoot, dbRel); err == nil {
		exists = true
		if err := os.MkdirAll(scratchDir, 0o700); err != nil {
			return false, snap, err
		}
		tmpDB := filepath.Join(scratchDir, "dst.db")
		if err := snapshotSQLite(ctx, filepath.Join(dstDir, dbRel), tmpDB, filepath.Join(scratchDir, "wal")); err != nil {
			return false, snap, err
		}
		if snap.DBHash, err = hashFile(tmpDB); err != nil {
			return false, snap, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, err
	}

	brainRel := filepath.Join("brain", native)
	if fi, err := dstRoot.Lstat(brainRel); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 || !fi.IsDir() {
			return false, snap, errors.New("agy-acp: target brain path is not a real directory")
		}
		exists = true
		if snap.BrainFiles, err = walkBrainTree(dstRoot, brainRel, ""); err != nil {
			return false, snap, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, err
	}

	annRel := filepath.Join("annotations", native+".pbtxt")
	if _, err := statRealRegular(dstRoot, annRel); err == nil {
		exists = true
		if snap.AnnHash, err = hashRootFile(dstRoot, annRel, maxAnnotationBytes); err != nil {
			return false, snap, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, snap, err
	}
	return exists, snap, nil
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

func walkBrainTree(root *os.Root, brainRel, dstAbs string) (map[string]string, error) {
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
				h, err = copyRootFile(root, childRel, filepath.Join(dstAbs, childSub), maxBrainBytes)
			} else {
				h, err = hashRootFile(root, childRel, maxBrainBytes)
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

func copyRootFile(srcRoot *os.Root, srcRel, dstAbs string, maxBytes int64) (string, error) {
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
	err = errors.Join(copyErr, out.Sync(), out.Close())
	if err != nil || n > maxBytes {
		_ = os.Remove(dstAbs)
		return "", cmp.Or(err, errors.New("agy-acp: file exceeds size limit"))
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
	if err := errors.Join(copyErr, out.Close()); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return nil
}

func hashReader(r io.Reader, maxBytes int64) (string, error) {
	h := sha256.New()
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

func hashFile(path string) (string, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return hashReader(f, 0)
}

func hashRootFile(root *os.Root, rel string, maxBytes int64) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	return hashReader(f, maxBytes)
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
