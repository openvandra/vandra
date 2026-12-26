package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app"
)

type device struct {
	Keypair keywire.Keypair   `json:"keypair"`
	Network keywire.NetworkID `json:"network"`
	Records [][]byte          `json:"records"`
}

func loadDevice(path string) (device, error) {
	f, err := os.Open(path)
	if err != nil {
		return device{}, err
	}
	defer func() { _ = f.Close() }()
	const maxState = 3 << 20
	b, err := io.ReadAll(io.LimitReader(f, maxState+1))
	if err != nil {
		return device{}, err
	}
	if len(b) > maxState {
		return device{}, errors.New("device state file is too large")
	}
	var d device
	err = json.Unmarshal(b, &d)
	return d, err
}

func (d device) save(path string) error {
	b, err := json.Marshal(d)
	if err != nil {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

func (d device) open() (*keywire.Network, *keywire.Roster, error) {
	store := keywire.MemoryRosterStore()
	if err := store.Save(d.Records); err != nil {
		return nil, nil, err
	}
	roster, err := keywire.OpenRoster(d.Network, store, time.Now, app.Domain)
	if err != nil {
		return nil, nil, err
	}
	storeState, err := state.NewMemStore(state.DefaultMemLimits())
	if err != nil {
		return nil, nil, err
	}
	st, err := state.Open(context.Background(), state.Options{Store: storeState})
	if err != nil {
		return nil, nil, err
	}
	n, err := keywire.New(keywire.Config{Domain: app.Domain,
		App: "vandra", Passive: true, Extensions: []keywire.Extension{st.Extension()}, Network: d.Network, Keypair: d.Keypair, Limits: keywire.DefaultLimits(), Roster: roster,
	})
	return n, roster, err
}
