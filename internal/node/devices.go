package node

import (
	"cmp"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/nodekit"
)

const maxDevices = 256
const maxDevicesFile = 64 << 10

// devices combines roster members with display-only connection history.
type devices struct {
	path         string
	appPath      string
	endpoints    *endpointPublisher
	appMu        sync.Mutex
	now          func() time.Time
	seenInterval time.Duration
	onChange     func()
	roster       *keywire.Roster
	signer       keywire.Signer

	mu       sync.Mutex
	app      keywire.Key
	seenKeys map[keywire.Key]seenTime
	renewal  nodekit.Renewal
	// handoffs holds the handoff each device let in by one used, while
	// this Node runs.
	handoffs  map[keywire.Key]string
	live      map[keywire.Key]map[*keywire.Conn]struct{}
	liveCount int
}

type seenTime struct{ current, stored int64 }

// Device is a roster member and the last time it connected.
type Device struct {
	AdmissionPlugin  string `json:"admission_plugin,omitempty"`
	AdmissionSubject string `json:"admission_subject,omitempty"`
	Key              string `json:"key"`
	Name             string `json:"name"`
	OS               string `json:"os,omitempty"`
	PairedMs         int64  `json:"paired_ms"`
	ExpiresMs        int64  `json:"expires_ms"`
	LastSeenMs       int64  `json:"last_seen_ms,omitempty"`
	App              bool   `json:"app,omitempty"`
	Temporary        bool   `json:"temporary,omitempty"`
	// Node names the owner whose record identifies this app.
	Node string `json:"node,omitempty"`
	// NodeKey is that Node's static key, in hex.
	NodeKey string `json:"node_key,omitempty"`
}

func loadDevices(dir string, id identity, endpoints *endpointPublisher) (*devices, error) {
	d := &devices{path: filepath.Join(dir, "seen.json"), appPath: filepath.Join(dir, "app-device.json"), now: time.Now, seenInterval: time.Hour,
		endpoints: endpoints, roster: id.Roster, signer: id.Signer, seenKeys: map[keywire.Key]seenTime{}, live: map[keywire.Key]map[*keywire.Conn]struct{}{}}
	d.renewal = nodekit.Renewal{Roster: d.roster, Signer: d.signer, Now: func() time.Time { return d.now() }}
	if _, err := os.Stat(d.appPath); err == nil {
		kp, err := loadAppKey(d.appPath)
		if err != nil {
			return nil, err
		}
		d.app = kp.Public
		for _, member := range d.roster.Members() {
			if member.Key == d.app {
				if _, err := d.grantMember(d.app, appDeviceName, osMeta(nodeOS())); err != nil {
					return nil, err
				}
				break
			}
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if err := d.endpoints.setApp(d.app); err != nil {
		return nil, err
	}
	f, err := os.Open(d.path)
	if errors.Is(err, fs.ErrNotExist) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, maxDevicesFile+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxDevicesFile {
		return nil, errors.New("node: seen file is too large")
	}
	var seen map[string]int64
	if err := json.Unmarshal(b, &seen); err != nil {
		return nil, fmt.Errorf("node: %s: %w", d.path, err)
	}
	if len(seen) > maxDevices {
		return nil, errors.New("node: too many seen devices")
	}
	for key, ms := range seen {
		raw, err := hex.DecodeString(key)
		if err != nil || len(raw) != 32 {
			return nil, fmt.Errorf("node: %s has a malformed key", d.path)
		}
		d.seenKeys[keywire.Key(raw)] = seenTime{ms, ms}
	}
	return d, nil
}

func (d *devices) list() []Device {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sorted()
}

// sorted and save are called with mu held.
func (d *devices) sorted() []Device {
	members := d.roster.Members()
	owners := map[string]keywire.Owner{}
	for _, o := range d.roster.Owners() {
		if app := decodeDeviceMeta(o.Meta).App; app != "" {
			owners[app] = o
		}
	}
	list := make([]Device, 0, len(members))
	for _, m := range members {
		meta := decodeDeviceMeta(m.Meta)
		os := meta.OS
		dev := Device{AdmissionPlugin: meta.AdmissionPlugin, AdmissionSubject: meta.AdmissionSubject, Key: m.Key.String(), Name: m.Name, OS: os, PairedMs: int64(m.Seq), ExpiresMs: int64(m.ExpiresMs), LastSeenMs: d.seenKeys[m.Key].current, App: m.Key == d.app || m.Name == appDeviceName, Temporary: m.Temporary}
		if o, ok := owners[m.Key.String()]; ok {
			dev.App = true
			dev.Node, dev.NodeKey = o.Name, o.NoiseKey.String()
		}
		list = append(list, dev)
	}
	slices.SortFunc(list, func(a, b Device) int {
		return cmp.Or(cmp.Compare(a.PairedMs, b.PairedMs), strings.Compare(a.Key, b.Key))
	})
	return list
}

func (d *devices) save() error {
	seen := make(map[string]int64)
	for _, member := range d.roster.Members() {
		if ms := d.seenKeys[member.Key].stored; ms != 0 {
			seen[member.Key.String()] = ms
		}
	}
	b, err := json.Marshal(seen)
	if err != nil {
		return err
	}
	if err := writeFile(d.path, b); err != nil {
		return err
	}
	for key := range d.seenKeys {
		if _, ok := seen[key.String()]; !ok {
			delete(d.seenKeys, key)
		}
	}
	return nil
}

func (d *devices) seen(k keywire.Key) error {
	changed := false
	defer func() {
		if changed {
			d.changed()
		}
	}()
	d.mu.Lock()
	defer d.mu.Unlock()
	role, _, ok := d.roster.Admit(k)
	if !ok || role != keywire.RoleMember {
		return nil
	}
	if _, err := d.renewal.Renew(k); err != nil {
		return err
	}
	dev := d.seenKeys[k]
	before := dev.current
	dev.current = d.now().UnixMilli()
	changed = before != dev.current
	d.seenKeys[k] = dev
	if dev.stored != 0 && dev.current-dev.stored < d.seenInterval.Milliseconds() {
		return nil
	}
	stored := dev.stored
	dev.stored = dev.current
	d.seenKeys[k] = dev
	if err := d.save(); err != nil {
		dev.stored = stored
		d.seenKeys[k] = dev
		return err
	}
	return nil
}
