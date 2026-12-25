package app

import (
	"bytes"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"io"
	"os"
	"runtime"

	"github.com/openvandra/vandra/internal/apppb"
)

func (a *App) readSealRoot(id string) ([]byte, error) {
	f, err := os.Open(a.exitKeyPath(id) + ".seal")
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 33))
	if err != nil || len(b) != 32 {
		clear(b)
		return nil, errors.New("invalid Exit seal root")
	}
	return b, nil
}

// Owner Nodes can independently upgrade an existing Exit. The lower digest
// wins even if neither copy of the public Exit record has changed.
func (a *App) sealRoot(id string, incoming []byte) ([]byte, error) {
	a.sealMu.Lock()
	defer a.sealMu.Unlock()
	current, err := a.readSealRoot(id)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	if current != nil {
		left, right := sha256.Sum256(current), sha256.Sum256(incoming)
		if incoming == nil || bytes.Compare(left[:], right[:]) <= 0 {
			return current, nil
		}
		clear(current)
	}
	if incoming == nil {
		incoming = make([]byte, 32)
		defer clear(incoming)
		if _, err = rand.Read(incoming); err != nil {
			return nil, err
		}
	}
	path := a.exitKeyPath(id) + ".seal"
	if err = os.MkdirAll(dirOf(path), 0700); err != nil {
		return nil, err
	}
	if err = writeFile(dirOf(path), path, incoming); err != nil {
		return nil, err
	}
	// Without its name on disk, a crash would lose the root every sealed
	// snapshot of this Exit needs.
	if err = syncDirectory(dirOf(path)); err != nil {
		return nil, err
	}
	return bytes.Clone(incoming), nil
}

func (a *App) removeExitKeys(id string) {
	a.sealMu.Lock()
	defer a.sealMu.Unlock()
	_ = os.Remove(a.exitKeyPath(id))
	_ = os.Remove(a.exitKeyPath(id) + ".seal")
}

func (a *App) sealTurn(id string, open *apppb.EngineOpen, turn *apppb.BridgeTurn) error {
	turn.SealKey = nil
	if open.Agent != "claude" || open.Session == "" || turn.Conversation == "" {
		return nil
	}
	root, err := a.sealRoot(id, nil)
	if err != nil {
		return err
	}
	defer clear(root)
	var info []byte
	for _, part := range []string{"conv", id, open.Agent, open.Session, turn.Conversation} {
		info = binary.BigEndian.AppendUint32(info, uint32(len(part)))
		info = append(info, part...)
	}
	turn.SealKey, err = hkdf.Key(sha256.New, root, []byte("vandra.exit.seal.v2"), string(info), 32)
	return err
}

// syncDirectory makes dir's entries durable; Windows cannot sync a
// directory, and needs no more than its rename.
func syncDirectory(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(d.Sync(), d.Close())
}
