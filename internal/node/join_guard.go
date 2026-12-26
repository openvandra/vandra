package node

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/app"
)

func guardJoin(cfg JoinConfig) error {
	records, err := (&rosterFile{path: filepath.Join(cfg.Dir, "roster.json")}).Load()
	if err != nil {
		return err
	}
	if len(records) == 0 {
		return nil
	}
	b, err := os.ReadFile(filepath.Join(cfg.Dir, "identity.json"))
	if err != nil {
		return err
	}
	id, err := decodeIdentity(cfg.Dir, b)
	if err != nil {
		return err
	}
	store := keywire.MemoryRosterStore()
	if err := store.Save(records); err != nil {
		return err
	}
	r, err := keywire.OpenRoster(id.Network, store, time.Now, app.Domain)
	if err != nil {
		return err
	}
	if len(records) == len(r.Records()) && r.Pristine(id.Signer.Public(), id.Keypair.Public) {
		return nil
	}
	if !cfg.Force {
		return errors.New("node: roster has existing devices or owners; use --force to discard it")
	}
	_, err = fmt.Fprintf(cfg.Out, "Discarding network %.12s: %d devices, %d owners.\n", hex.EncodeToString(id.Network[:]), len(r.Members()), len(r.Owners()))
	return err
}
