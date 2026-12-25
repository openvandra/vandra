package node

import (
	"encoding/hex"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

type appDevices struct {
	devs     *devices
	pairings *pairings
	invite   func() ([]string, string, time.Time, error)
	handoff  func(session string) (string, []string, time.Time, error)
}

var _ app.Devices = (*appDevices)(nil)

func (d *appDevices) Revoke(key string) (bool, error) {
	if len(key) != 64 {
		return false, errors.New("device key must be 64 hex characters")
	}
	if _, err := hex.DecodeString(key); err != nil {
		return false, err
	}
	removed, err := d.devs.revoke(key)
	if errors.Is(err, errDeviceNotFound) {
		return false, nil
	}
	return removed != "", err
}

func (d *appDevices) AnswerPairing(id string, allow bool) bool {
	return d.pairings.answer(id, allow)
}

func (d *appDevices) Invite() ([]string, string, time.Time, error) {
	return d.invite()
}

func (d *appDevices) Handoff(session string) (string, []string, time.Time, error) {
	return d.handoff(session)
}

func (d *appDevices) Standing(key string) (member, temporary bool) {
	k, ok := parseKey(key)
	if !ok {
		return false, false
	}
	return d.devs.standing(k)
}

func (d *appDevices) Rename(key, name string) (bool, error) {
	k, ok := parseKey(key)
	if !ok {
		return false, nil
	}
	return d.devs.rename(k, name)
}

func (d *appDevices) Keep(key string) (bool, error) {
	k, ok := parseKey(key)
	if !ok {
		return false, nil
	}
	return d.devs.keepTemporary(k)
}
