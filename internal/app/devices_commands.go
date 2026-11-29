package app

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// revokeDevice and answerPairing only record the intent: handlers run inside
// the store's write transaction, and the Node answers by publishing the
// collections again, so devicesLoop calls it after the transaction.
func (a *App) revokeDevice(tx state.Tx, peer keywire.Peer, m *apppb.RevokeDevice) error {
	key := m.GetKey()
	if err := validDeviceKey(key); err != nil {
		return err
	}
	if a.Devices == nil {
		return noDevices()
	}
	if key != peer.Key.String() && a.temporary(peer) {
		return temporaryForbidden()
	}
	if _, ok, err := tx.Get(devicesName, key); err != nil {
		return err
	} else if !ok {
		return &state.Rejection{Code: "not_found", Message: "no paired device " + key}
	}
	a.mu.Lock()
	a.pendingRevokes[key] = struct{}{}
	a.mu.Unlock()
	a.wakeDevices()
	return nil
}

func (a *App) answerPairing(tx state.Tx, peer keywire.Peer, m *apppb.AnswerPairing) error {
	id := m.GetId()
	if id == "" || len(id) > 64 {
		return invalid("pairing id must be 1 to 64 bytes")
	}
	if a.Devices == nil {
		return noDevices()
	}
	if a.temporary(peer) {
		return temporaryForbidden()
	}
	if _, ok, err := tx.Get(pairings, id); err != nil {
		return err
	} else if !ok {
		return &state.Rejection{Code: "not_found", Message: "no pairing waiting under " + id}
	}
	a.mu.Lock()
	a.pendingAnswers[id] = pairingAnswer{allow: m.GetAllow()}
	a.mu.Unlock()
	a.wakeDevices()
	return nil
}

// keepDevice records the intent to keep a temporary device, which only a
// device that is not temporary may ask for: not even the device itself.
func (a *App) keepDevice(_ state.Tx, peer keywire.Peer, m *apppb.KeepDevice) error {
	key := m.GetKey()
	if err := validDeviceKey(key); err != nil {
		return err
	}
	if a.Devices == nil {
		return noDevices()
	}
	if !device(peer) || a.temporary(peer) {
		return temporaryForbidden()
	}
	member, temporary := a.Devices.Standing(key)
	switch {
	case !member:
		return &state.Rejection{Code: "not_found", Message: "no paired device " + key}
	case !temporary:
		return &state.Rejection{Code: "not_temporary", Message: "the device is not temporary"}
	}
	a.mu.Lock()
	a.pendingKeeps[key] = struct{}{}
	a.mu.Unlock()
	a.wakeDevices()
	return nil
}

// renameDevice records the intent to name a device anew. Only a device
// that is not temporary may ask, and not for a desktop app: its Node names
// it.
func (a *App) renameDevice(tx state.Tx, peer keywire.Peer, m *apppb.RenameDevice) error {
	key := m.GetKey()
	if err := validDeviceKey(key); err != nil {
		return err
	}
	name, err := deviceName(m.GetName())
	if err != nil {
		return err
	}
	if a.Devices == nil {
		return noDevices()
	}
	if !device(peer) || a.temporary(peer) {
		return temporaryForbidden()
	}
	b, ok, err := tx.Get(devicesName, key)
	if err != nil {
		return err
	}
	if !ok {
		return &state.Rejection{Code: "not_found", Message: "no paired device " + key}
	}
	var d apppb.Device
	if err := proto.Unmarshal(b, &d); err != nil {
		return err
	}
	if d.GetApp() {
		return &state.Rejection{Code: "forbidden", Message: "a desktop app is named by its Node"}
	}
	a.mu.Lock()
	a.pendingRenames[key] = name
	a.mu.Unlock()
	a.wakeDevices()
	return nil
}

// deviceName is a name as a device may be given one: trimmed, 1 to 64
// bytes of UTF-8 without control characters, as the roster holds it.
func deviceName(s string) (string, error) {
	name := strings.TrimSpace(s)
	if name == "" || len(name) > 64 || !utf8.ValidString(name) || strings.ContainsFunc(name, unicode.IsControl) {
		return "", invalid("a device name must be 1 to 64 bytes of text")
	}
	return name, nil
}

// temporary tells whether peer is a temporary device, which may only
// revoke itself.
func (a *App) temporary(peer keywire.Peer) bool {
	_, temporary := a.Devices.Standing(peer.Key.String())
	return temporary
}

func temporaryForbidden() error {
	return &state.Rejection{Code: "forbidden", Message: "only a paired device manages devices; a temporary one only revokes itself"}
}

func noDevices() error {
	return &state.Rejection{Code: "unavailable", Message: "this Node manages no devices"}
}

func validDeviceKey(key string) error {
	if len(key) != 64 {
		return invalid("device key must be 64 lowercase hex digits")
	}
	for _, c := range []byte(key) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return invalid("device key must be 64 lowercase hex digits")
		}
	}
	return nil
}

type pairingAnswer struct {
	allow bool
}

func (a *App) wakeDevices() {
	select {
	case a.devicesWake <- struct{}{}:
	default:
	}
}

func (a *App) devicesLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.devicesWake:
		}
		a.mu.Lock()
		revokes, answers, keeps, renames := a.pendingRevokes, a.pendingAnswers, a.pendingKeeps, a.pendingRenames
		a.pendingRevokes = map[string]struct{}{}
		a.pendingAnswers = map[string]pairingAnswer{}
		a.pendingKeeps = map[string]struct{}{}
		a.pendingRenames = map[string]string{}
		a.mu.Unlock()
		// The Node is the authority and republishes the collections, so
		// errors and missing targets need no local outcome.
		for key := range revokes {
			_, _ = a.Devices.Revoke(key)
		}
		for id, answer := range answers {
			_ = a.Devices.AnswerPairing(id, answer.allow)
		}
		for key := range keeps {
			_, _ = a.Devices.Keep(key)
		}
		for key, name := range renames {
			_, _ = a.Devices.Rename(key, name)
		}
	}
}
