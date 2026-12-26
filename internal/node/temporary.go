package node

import (
	"encoding/hex"
	"time"

	"github.com/openvandra/keywire/go"
)

// standing tells whether key is a member whose grant has not run out,
// and whether it is temporary. It allows no grace: what a temporary device
// may do ends when its grant does.
func (d *devices) standing(key keywire.Key) (member, temporary bool) {
	now := uint64(max(0, d.now().UnixMilli()))
	for _, m := range d.roster.Members() {
		if m.Key == key {
			return m.ExpiresMs > now, m.ExpiresMs > now && m.Temporary
		}
	}
	return false, false
}

// keepTemporary makes a temporary member a member like any other. ok is
// false unless key is a temporary member whose grant has not run out.
func (d *devices) keepTemporary(key keywire.Key) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.renewal.Keep(key)
}

// rename grants the member with key its record again under name, as it
// was otherwise: the newer record names it for the whole Network. A
// desktop app keeps the name its Node gives it.
func (d *devices) rename(key keywire.Key, name string) (bool, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if key == d.app {
		return false, nil
	}
	for _, m := range d.roster.Members() {
		if m.Key != key {
			continue
		}
		if m.Name == appDeviceName {
			return false, nil
		}
		if m.Name == name {
			return true, nil
		}
		return true, d.roster.Grant(d.signer, keywire.Grant{Kind: keywire.GrantMember, Noise: key, Name: name, Meta: m.Meta, Expires: time.UnixMilli(int64(m.ExpiresMs)), Temporary: m.Temporary})
	}
	return false, nil
}

// handedOff notes the handoff a device is being let in by.
func (d *devices) handedOff(key keywire.Key, id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.handoffs == nil {
		d.handoffs = map[keywire.Key]string{}
	}
	// Bounded like the roster: entries of devices no longer members go.
	if len(d.handoffs) >= maxDevices {
		members := map[keywire.Key]bool{}
		for _, m := range d.roster.Members() {
			members[m.Key] = true
		}
		for k := range d.handoffs {
			if !members[k] {
				delete(d.handoffs, k)
			}
		}
	}
	d.handoffs[key] = id
}

func parseKey(s string) (keywire.Key, bool) {
	raw, err := hex.DecodeString(s)
	if err != nil || len(raw) != 32 {
		return keywire.Key{}, false
	}
	return keywire.Key(raw), true
}
