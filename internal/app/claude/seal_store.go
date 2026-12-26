package claude

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/openvandra/vandra/internal/bridge"
)

func sealDirectory(vault, id string, create bool) (*os.Root, error) {
	if vault == "" || !validKeptID(id) {
		return nil, os.ErrInvalid
	}
	path := vault
	for _, name := range []string{"sealed", id} {
		path = filepath.Join(path, name)
		if create {
			if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
				return nil, err
			}
		}
		if len(bridge.RootID(path)) == 0 {
			return nil, os.ErrPermission
		}
	}
	return os.OpenRoot(path)
}

func syncSealDir(root *os.Root) error {
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}

var errSealUnknown = errors.New("snapshot directory sync failed")

// The file is complete before rename. A surviving name is usable on restart
// only after authenticating the contents against the requested checkpoint.
func (a *Agent) publish(ctx context.Context, s sealContext, key, data []byte) error {
	b, err := s.encrypt(key, data)
	if err != nil {
		return err
	}
	root, err := sealDirectory(a.Vault, s.id, true)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	name := s.name()
	if _, err := root.Lstat(name); !os.IsNotExist(err) {
		return os.ErrExist
	}
	tmp := ".tmp-" + newID()
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = root.Remove(tmp) }()
	_, err = f.Write(b)
	if err == nil && a.sealStep != nil {
		a.sealStep("write")
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close(), ctx.Err()); err != nil {
		return err
	}
	if a.sealStep != nil {
		a.sealStep("file-sync")
	}
	if err = root.Rename(tmp, name); err != nil {
		return err
	}
	if a.sealStep != nil {
		a.sealStep("rename")
	}
	syncDir := syncSealDir
	if a.sealSync != nil {
		syncDir = a.sealSync
	}
	if err = syncDir(root); err != nil {
		_ = root.Remove(name)
		return errors.Join(errSealUnknown, err)
	}
	if a.sealStep != nil {
		a.sealStep("dir-sync")
	}
	if err = ctx.Err(); err != nil {
		_ = root.Remove(name)
		return err
	}
	return nil
}

// Called under mu. Never evict uncertain IDs during this process. If the
// bounded set fills, rely on borrower checkpoints until the next startup.
func (a *Agent) sealAvailable(id string) bool {
	return !a.sealing[id] && !a.unknownSeals[id] && len(a.unknownSeals) < maxKept
}

// readSeal is called under mu, after authenticating the checkpoint binding.
func (a *Agent) readSeal(s sealContext, key []byte, digest [32]byte) []byte {
	if !a.sealAvailable(s.id) {
		return nil
	}
	return a.readSealFile(s, key, digest)
}

// readSealFile reads and opens s's sealed file, touching no state of a's
// that mu guards.
func (a *Agent) readSealFile(s sealContext, key []byte, digest [32]byte) []byte {
	root, err := sealDirectory(a.Vault, s.id, false)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	name := s.name()
	st, err := root.Lstat(name)
	if err != nil || st.Mode() != 0600 || time.Since(st.ModTime()) > keptTTL {
		return nil
	}
	f, err := root.Open(name)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxNative+sealOverhead+1))
	if err != nil {
		return nil
	}
	return s.decrypt(key, b, digest)
}

func (a *Agent) sealNative(ctx context.Context, k *keptRun, key, data, binding []byte) {
	defer clear(key)
	if a.Vault == "" || len(key) != 32 || ctx.Err() != nil {
		return
	}
	a.mu.Lock()
	if a.sealing == nil {
		a.sealing = map[string]bool{}
	}
	if !a.sealAvailable(k.ID) {
		a.mu.Unlock()
		return
	}
	a.sealing[k.ID] = true
	a.mu.Unlock()
	err := a.publish(ctx, snapshot(k, binding, uint64(len(data))), key, data)
	a.mu.Lock()
	delete(a.sealing, k.ID)
	if errors.Is(err, errSealUnknown) && len(a.unknownSeals) < maxKept {
		if a.unknownSeals == nil {
			a.unknownSeals = map[string]bool{}
		}
		a.unknownSeals[k.ID] = true
	}
	a.sweepSeals(time.Now())
	a.mu.Unlock()
	if err != nil {
		slog.Warn("seal", "outcome", "failed", "reason", "write_failed")
	}
}
