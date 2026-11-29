package app

import (
	"bytes"
	"crypto/sha256"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// What sessions agents start run where the call leaves it out: the
// Network's setting, shared by its Nodes, and each project's override,
// kept on its Node.
const (
	childDefaults   = "child_defaults"
	childDefaultsID = "network"
	projectDefaults = "project_child_defaults"
	// projectDefaultsCount keeps the number of rows in projectDefaults, in
	// its row projectCountID, so the limit holds without reading them.
	projectDefaultsCount = "project-child-defaults-count"
	maxAgentDefaults     = 64
	maxEffortID          = 64
)

var childDefaultsForbidden = &state.Rejection{Code: "forbidden", Message: "only the Network's devices set what started sessions run"}

// cleanDefaults checks d and drops its rows that set nothing.
func cleanDefaults(d *apppb.ChildDefaults) error {
	if d.GetAgent() != "" && !validAgentID(d.GetAgent()) {
		return invalid("no such agent id " + d.GetAgent())
	}
	if len(d.GetAgents()) > maxAgentDefaults {
		return invalid("at most 64 agents")
	}
	if d.GetChangedMs() < 0 {
		return invalid("malformed time")
	}
	seen := map[string]bool{}
	rows := d.GetAgents()[:0]
	for _, r := range d.GetAgents() {
		if !validAgentID(r.GetAgent()) {
			return invalid("no such agent id " + r.GetAgent())
		}
		if seen[r.GetAgent()] {
			return invalid("one row per agent")
		}
		seen[r.GetAgent()] = true
		if m := r.GetModel(); m != nil {
			if m.GetProvider() != "" && !validID(m.GetProvider()) {
				return invalid("provider id must be 26 lowercase base32 characters")
			}
			if m.GetModel() != "" && !validModel(m.GetModel()) {
				return invalid("a model id is up to 128 letters, digits and . _ - : / @ [ ]")
			}
		}
		if len(r.GetEffort()) > maxEffortID || !utf8.ValidString(r.GetEffort()) || !printable(r.GetEffort()) {
			return invalid("an effort is at most 64 bytes of text")
		}
		if r.GetModel() != nil || r.GetEffort() != "" {
			rows = append(rows, r)
		}
	}
	d.Agents = rows
	return nil
}

// emptyDefaults says whether d sets nothing.
func emptyDefaults(d *apppb.ChildDefaults) bool {
	return d.GetAgent() == "" && len(d.GetAgents()) == 0
}

func loadChildDefaults(tx state.Tx, collection, id string) (*apppb.ChildDefaults, error) {
	d := &apppb.ChildDefaults{}
	b, ok, err := tx.Get(collection, id)
	if err != nil || !ok {
		return d, err
	}
	return d, proto.Unmarshal(b, d)
}

func (a *App) saveChildDefaults(tx state.Tx, peer keywire.Peer, m *apppb.SaveChildDefaults) error {
	if !device(peer) {
		return childDefaultsForbidden
	}
	next := proto.CloneOf(m.GetDefaults())
	if next == nil {
		next = &apppb.ChildDefaults{}
	}
	if err := cleanDefaults(next); err != nil {
		return err
	}
	held, err := loadChildDefaults(tx, childDefaults, childDefaultsID)
	if err != nil {
		return err
	}
	next.ChangedMs = max(time.Now().UnixMilli(), held.GetChangedMs()+1)
	signal(a.childDefaultsChanged)
	return putMessage(tx, childDefaults, childDefaultsID, next)
}

// takeChildDefaults keeps theirs, another Node's setting, where it is
// newer than this Node's.
func takeChildDefaults(tx state.Tx, theirs *apppb.ChildDefaults) (bool, error) {
	held, err := loadChildDefaults(tx, childDefaults, childDefaultsID)
	if err != nil || !defaultsNewer(theirs, held) {
		return false, err
	}
	return true, putMessage(tx, childDefaults, childDefaultsID, theirs)
}

// defaultsNewer tells whether setting x replaces y: the later change, at
// a tie the larger sum.
func defaultsNewer(x, y *apppb.ChildDefaults) bool {
	if x.GetChangedMs() != y.GetChangedMs() {
		return x.GetChangedMs() > y.GetChangedMs()
	}
	xs, ys := defaultsSum(x), defaultsSum(y)
	return bytes.Compare(xs[:], ys[:]) > 0
}

func defaultsSum(d *apppb.ChildDefaults) [32]byte {
	b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(d)
	return sha256.Sum256(b)
}

func (a *App) setProjectDefaults(tx state.Tx, peer keywire.Peer, m *apppb.SetProjectChildDefaults) error {
	if !device(peer) {
		return childDefaultsForbidden
	}
	// Kept as sessions name the directory, its links resolved.
	path := m.GetPath()
	if cleanAbs(path) {
		path = realDir(path)
	}
	if !cleanAbs(path) || len(path) > maxProjectPath {
		return invalid("path must be an absolute, clean path of at most 256 bytes")
	}
	next := proto.CloneOf(m.GetDefaults())
	if next == nil {
		next = &apppb.ChildDefaults{}
	}
	if err := cleanDefaults(next); err != nil {
		return err
	}
	_, exists, err := tx.Get(projectDefaults, path)
	if err != nil {
		return err
	}
	n, err := countProjectDefaults(tx)
	if err != nil {
		return err
	}
	if emptyDefaults(next) {
		if !exists {
			return nil
		}
		if err := tx.Put(projectDefaultsCount, projectCountID, []byte(strconv.Itoa(n-1))); err != nil {
			return err
		}
		return tx.Delete(projectDefaults, path)
	}
	if !exists {
		if n >= maxProjects {
			return &state.Rejection{Code: "limit", Message: "a Node keeps the defaults of at most 200 projects"}
		}
		if err := tx.Put(projectDefaultsCount, projectCountID, []byte(strconv.Itoa(n+1))); err != nil {
			return err
		}
	}
	next.ChangedMs = time.Now().UnixMilli()
	return putMessage(tx, projectDefaults, path, next)
}

func countProjectDefaults(tx state.Tx) (int, error) {
	b, ok, err := tx.Get(projectDefaultsCount, projectCountID)
	if err != nil || !ok {
		return 0, err
	}
	return strconv.Atoi(string(b))
}
