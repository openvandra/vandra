package app

import (
	"context"
	"fmt"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	maxDevices  = 256
	maxPairings = 16
)

// Devices are the devices paired with the Node, which the Node keeps and
// clients see and manage through the "devices" and "pairings" collections.
type Devices interface {
	// Revoke unpairs the device with key, in hex, and closes its
	// connections; ok is false if there is none.
	Revoke(key string) (ok bool, err error)
	// AnswerPairing lets the waiting device id in or turns it away. ok is
	// false if none waits under id.
	AnswerPairing(id string, allow bool) (ok bool)
	// Invite opens a new invite and returns links to pair by and, while a
	// relay naming a page is connected, a code to type on that page
	// to find this Node from elsewhere.
	Invite() (links []string, reach string, expires time.Time, err error)
	// Handoff opens a handoff invite to session, replacing any open one,
	// and returns its id and the links to pair by.
	Handoff(session string) (id string, links []string, expires time.Time, err error)
	// Standing tells whether the device with key, in hex, is a member not
	// yet lapsed, and whether it is temporary.
	Standing(key string) (member, temporary bool)
	// Keep makes the temporary device with key a device like any other.
	// ok is false if it is no temporary member not yet lapsed.
	Keep(key string) (ok bool, err error)
	// Rename names the device with key anew, for the whole Network. ok is
	// false if it is no member, or a desktop app, which its Node names.
	Rename(key, name string) (ok bool, err error)
}

// DeviceInfo is a paired device, as SetDevices publishes it.
type DeviceInfo struct {
	Key                  string
	Name                 string
	OS                   string
	ExpiresMs            int64
	PairedMs, LastSeenMs int64
	App, Online          bool
	Temporary            bool
	// Handoff is the id of the handoff the device paired through.
	Handoff string
	// Node names the Node a desktop app is the app of, and NodeKey is its
	// static key in hex.
	Node, NodeKey string
}

// PairingInfo is a device waiting to be let in, as SetPairings publishes it.
type PairingInfo struct {
	ID, Key, Code        string
	Kind                 keywire.PairKind
	Name                 string
	StartedMs, ExpiresMs int64
	// OS is the operating system the waiting device says it runs.
	OS string
}

// SetDevices replaces the "devices" collection with list.
func (a *App) SetDevices(ctx context.Context, list []DeviceInfo) error {
	if len(list) > maxDevices {
		return fmt.Errorf("at most %d devices may be published", maxDevices)
	}
	a.deviceListsMu.Lock()
	defer a.deviceListsMu.Unlock()
	listed := map[string]struct{}{}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		clear(listed)
		for _, d := range list {
			renamed := false
			if _, had := a.devicesListed[d.Key]; had {
				if oldB, ok, err := tx.Get(devicesName, d.Key); err != nil {
					return err
				} else if ok {
					var old apppb.Device
					if proto.Unmarshal(oldB, &old) == nil && old.GetName() != d.Name {
						renamed = true
					}
				}
			}
			b, err := proto.Marshal(&apppb.Device{Key: d.Key, PairedMs: d.PairedMs, LastSeenMs: d.LastSeenMs, App: d.App, Online: d.Online, Name: d.Name, ExpiresMs: d.ExpiresMs, Os: d.OS, Temporary: d.Temporary, Handoff: d.Handoff, Node: d.Node, NodeKey: d.NodeKey})
			if err != nil {
				return err
			}
			if err := tx.Put(devicesName, d.Key, b); err != nil {
				return err
			}
			if renamed {
				a.mu.Lock()
				actor := a.activeRenames[d.Key]
				a.mu.Unlock()
				if err := a.deviceRenamed(tx, d.Key, actor); err != nil {
					return err
				}
			}
			listed[d.Key] = struct{}{}
		}
		for key := range a.devicesListed {
			if _, ok := listed[key]; !ok {
				if err := tx.Delete(devicesName, key); err != nil {
					return err
				}
				a.mu.Lock()
				actor := a.activeRevokes[key]
				a.mu.Unlock()
				if err := a.deviceRevoked(tx, key, actor); err != nil {
					return err
				}
				if err := a.revokeTokensOf(tx, key); err != nil {
					return err
				}
			}
		}
		a.mu.Lock()
		for key := range a.pendingRevokes {
			if _, ok := listed[key]; !ok {
				delete(a.pendingRevokes, key)
			}
		}
		a.mu.Unlock()
		return nil
	})
	if err == nil {
		a.devicesListed = listed
	}
	return err
}

// SetPairings replaces the "pairings" collection with list.
func (a *App) SetPairings(ctx context.Context, list []PairingInfo) error {
	if len(list) > maxPairings {
		return fmt.Errorf("at most %d pairings may be published", maxPairings)
	}
	a.deviceListsMu.Lock()
	defer a.deviceListsMu.Unlock()
	listed := map[string]struct{}{}
	var answered []string
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		clear(listed)
		answered = answered[:0]
		for _, p := range list {
			b, err := proto.Marshal(&apppb.Pairing{Id: p.ID, Key: p.Key, Code: p.Code, StartedMs: p.StartedMs, ExpiresMs: p.ExpiresMs, Node: p.Kind == keywire.PairNode, Name: p.Name, Os: p.OS})
			if err != nil {
				return err
			}
			if err := tx.Put(pairings, p.ID, b); err != nil {
				return err
			}
			if _, had := a.pairingsListed[p.ID]; !had {
				if err := a.pairingRequested(tx, p.ID, p.Kind == keywire.PairNode); err != nil {
					return err
				}
			}
			listed[p.ID] = struct{}{}
		}
		for id := range a.pairingsListed {
			if _, ok := listed[id]; !ok {
				if err := tx.Delete(pairings, id); err != nil {
					return err
				}
				a.mu.Lock()
				ans, ok := a.activeAnswers[id]
				a.mu.Unlock()
				if ok {
					if err := a.pairingAnswered(tx, id, ans.allow, ans.actor); err != nil {
						return err
					}
					answered = append(answered, id)
				}
			}
		}
		a.mu.Lock()
		for id := range a.pendingAnswers {
			if _, ok := listed[id]; !ok {
				delete(a.pendingAnswers, id)
			}
		}
		a.mu.Unlock()
		return nil
	})
	if err == nil {
		a.pairingsListed = listed
		if len(answered) > 0 {
			a.mu.Lock()
			for _, id := range answered {
				delete(a.activeAnswers, id)
			}
			a.mu.Unlock()
		}
	}
	return err
}
