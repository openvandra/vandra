package providerlease

import (
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"sync/atomic"

	"github.com/openvandra/vandra/internal/app/internal/providersecret"
)

var (
	ErrCapacity      = errors.New("lease capacity")
	ErrNotDispatched = errors.New("not_dispatched")
	ErrWithdrawn     = errors.New("provider_withdrawn")
	identifier       = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,128}$`)
	entryID          = regexp.MustCompile(`^[a-z2-7]{26}$`)
)

type Delivery string

const (
	File Delivery = "file"
	Env  Delivery = "env"
)

type State string

const (
	Closed        State = "closed"
	Open          State = "open"
	Ended         State = "ended"
	Withdrawn     State = "withdrawn"
	NotDispatched State = "not_dispatched"
)

type Binding struct {
	Node, Holder, Turn, Attempt, Instance, Entry string
	Credential                                   providersecret.Metadata
	Delivery                                     Delivery
}

type Record struct {
	Binding
	State      State
	Generation uint64
	Dispatched bool
	Path       string
	Tag        [16]byte
}

type Hooks struct {
	Check     func(Binding) error
	Read      func(Binding) ([]byte, error)
	Stop      func(Record)
	Interrupt func(Record, error)
}

type Issuer struct {
	node, dir string
	hooks     Hooks
	ready     atomic.Bool
	startup   sync.Mutex
	count     atomic.Int32
	mu        sync.Mutex
	groups    map[scope]*guard
}

type scope struct{ holder, entry string }

type guard struct {
	sync.Mutex
	users  int
	active map[*Lease]bool
	files  map[string]*file
}

type file struct {
	record   Record
	identity os.FileInfo
	refs     int
	retired  bool
}

type Lease struct {
	cleanupPending bool
	issuer         *Issuer
	guard          *guard
	record         Record
}

func New(root, node string, hooks Hooks) (*Issuer, error) {
	if root == "" || !identifier.MatchString(node) || hooks.Check == nil || hooks.Read == nil || hooks.Stop == nil || hooks.Interrupt == nil {
		return nil, ErrNotDispatched
	}
	dir := filepath.Join(root, "Leases")
	if err := providersecret.PrivateDir(dir); err != nil {
		return nil, err
	}
	return &Issuer{dir: dir, node: node, hooks: hooks, groups: make(map[scope]*guard)}, nil
}

func (issuer *Issuer) path(binding Binding) string {
	if binding.Delivery == Env {
		return ""
	}
	return filepath.Join(issuer.dir, binding.Holder+"."+binding.Entry+"."+binding.Credential.KeyID)
}

func (issuer *Issuer) valid(binding Binding) bool {
	return binding.Node == issuer.node && identifier.MatchString(binding.Holder) && identifier.MatchString(binding.Turn) && identifier.MatchString(binding.Attempt) && identifier.MatchString(binding.Instance) && entryID.MatchString(binding.Entry) && binding.Credential.Valid() && (binding.Delivery == File || binding.Delivery == Env)
}

func (issuer *Issuer) Issue(binding Binding) (*Lease, error) {
	if !issuer.ready.Load() {
		return nil, ErrNotDispatched
	}
	return issuer.register(binding)
}

func (issuer *Issuer) register(binding Binding) (*Lease, error) {
	if !issuer.valid(binding) {
		return nil, ErrNotDispatched
	}
	if issuer.count.Add(1) > 64 {
		issuer.count.Add(-1)
		return nil, ErrCapacity
	}
	key := scope{binding.Holder, binding.Entry}
	issuer.mu.Lock()
	group := issuer.groups[key]
	if group == nil {
		group = &guard{active: make(map[*Lease]bool), files: make(map[string]*file)}
		issuer.groups[key] = group
	}
	group.users++
	issuer.mu.Unlock()
	group.Lock()
	defer group.Unlock()
	defer func() {
		issuer.mu.Lock()
		group.users--
		issuer.mu.Unlock()
		issuer.cleanup(key, group)
	}()
	if err := issuer.hooks.Check(binding); err != nil {
		issuer.count.Add(-1)
		return nil, err
	}
	record := Record{Binding: binding, State: Closed, Generation: 1, Path: issuer.path(binding)}
	lease := &Lease{issuer: issuer, guard: group, record: record}
	group.active[lease] = true
	return lease, nil
}

func (issuer *Issuer) cleanup(key scope, group *guard) {
	issuer.mu.Lock()
	defer issuer.mu.Unlock()
	if group.users == 0 && len(group.active) == 0 && len(group.files) == 0 && issuer.groups[key] == group {
		delete(issuer.groups, key)
	}
}

func (lease *Lease) Record() Record {
	lease.guard.Lock()
	defer lease.guard.Unlock()
	return lease.record
}

func (lease *Lease) Dispatch(generation uint64) error {
	lease.guard.Lock()
	defer lease.guard.Unlock()
	if lease.record.State != Closed || lease.record.Generation != generation || lease.record.Dispatched {
		return ErrNotDispatched
	}
	lease.record.Dispatched = true
	return nil
}

func (lease *Lease) Open(generation uint64, send func(Record, []byte) error) error {
	lease.guard.Lock()
	defer lease.guard.Unlock()
	record := &lease.record
	if record.State != Closed || !record.Dispatched || record.Generation != generation || send == nil {
		return ErrNotDispatched
	}
	value, err := lease.attach()
	if err != nil {
		return errors.Join(err, lease.finish(false))
	}
	record.State = Open
	record.Generation++
	if record.Delivery == File {
		lease.guard.files[record.Credential.KeyID].record = *record
	}
	if err = send(*record, value); err != nil {
		return errors.Join(err, lease.finish(true))
	}
	return nil
}

func (lease *Lease) attach() ([]byte, error) {
	record := &lease.record
	group := lease.guard
	key := record.Credential.KeyID
	shared := group.files[key]
	if shared != nil && (shared.record.Credential != record.Credential || shared.record.Instance != record.Instance) {
		return nil, ErrNotDispatched
	}
	var env []byte
	var identity os.FileInfo
	if record.Delivery == Env || shared == nil || shared.refs == 0 {
		value, err := lease.issuer.hooks.Read(record.Binding)
		if err != nil {
			return nil, err
		}
		if !record.Credential.Matches(value) {
			return nil, ErrNotDispatched
		}
		if record.Delivery == Env {
			env = value
		} else {
			if err = providersecret.WritePrivate(record.Path, value); err != nil {
				return nil, errors.Join(err, remove(record.Path))
			}
			rand.Read(record.Tag[:])
			identity, err = os.Lstat(record.Path)
			if err != nil {
				return nil, err
			}
		}
	}
	for id, other := range group.files {
		if id != key {
			other.retired = true
			if other.refs == 0 {
				if err := other.remove(); err != nil {
					if identity != nil {
						err = errors.Join(err, remove(record.Path))
					}
					return nil, err
				}
				lease.issuer.hooks.Stop(other.record)
				delete(group.files, id)
			}
		}
	}
	if record.Delivery == File {
		if shared == nil || shared.refs == 0 {
			shared = &file{record: *record, identity: identity}
			group.files[key] = shared
		}
		shared.refs++
		record.Tag = shared.record.Tag
	}
	return env, nil
}

func (shared *file) remove() error {
	info, err := os.Lstat(shared.record.Path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !os.SameFile(info, shared.identity) {
		return nil
	}
	return remove(shared.record.Path)
}

func remove(path string) error {
	err := os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}
