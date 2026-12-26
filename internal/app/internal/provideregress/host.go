package provideregress

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/openvandra/vandra/internal/app/internal/broker"
	"github.com/openvandra/vandra/internal/app/internal/plugin"
	"github.com/openvandra/vandra/internal/provider"
)

var ErrLimited = errors.New("rate_limited")

type Scope struct {
	Instance   string
	Generation plugin.Generation
	Process    string
	Entry      string
	Revision   uint64
	Call       string
	Purpose    string
}

type Access struct {
	Placed, Serve, Restricted, Fetch, Private bool
	Revision                                  uint64
}

type Audit struct {
	Code   string `json:"code"`
	Entry  string `json:"entry"`
	Digest string `json:"template_digest"`
}

type Policy struct {
	Access func(Scope, [32]byte) Access
	Secret func(context.Context, Scope) (string, error)
	Audit  func(Audit)
}

type Host struct {
	instance   string
	generation plugin.Generation
	policy     Policy
	key        [32]byte
	broker     broker.Instance
	Stderr     Stderr
	cache      *Cache
	mu         sync.Mutex
	calls      map[string]*call
	entries    map[string]*entryState
	active     int
	deletions  uint64
}

type entryState struct {
	history   [60]time.Time
	cursor    int
	pool      connectionPool
	suspended map[string]bool
	tokens    float64
	updated   time.Time
}

type Process struct {
	host *Host
	id   string
	link *broker.Envelope
}

type Entry struct {
	ID          string
	Revision    uint64
	Destination Destination
	Templates   []provider.Template
}

type call struct {
	scope       Scope
	process     *Process
	state       *entryState
	destination Destination
	templates   map[string]approved
	ctx         context.Context
	cancel      context.CancelFunc
}

func NewHost(instance string, generation plugin.Generation, policy Policy, cache *Cache) *Host {
	host := &Host{instance: instance, generation: generation, policy: policy, cache: cache, calls: map[string]*call{}, entries: map[string]*entryState{}}
	_, _ = rand.Read(host.key[:])
	return host
}

func (host *Host) Connect(conn io.ReadWriteCloser) *Process {
	process := &Process{host: host, id: rand.Text()}
	process.link = broker.ConnectHost(&host.broker, conn, process.handle)
	return process
}

func (process *Process) Close() {
	process.link.Close()
	host := process.host
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, live := range host.calls {
		if live.process == process {
			live.cancel()
		}
	}
}

func (host *Host) Restrict(entry string) {
	host.invalidate(entry, false)
}

// DeleteEntry retires rate and suspension state after the policy removes the entry.
func (host *Host) DeleteEntry(entry string) {
	if entry != "" {
		host.invalidate(entry, true)
	}
}

func (host *Host) invalidate(entry string, deleted bool) {
	defer host.cache.invalidate(host, entry)
	host.mu.Lock()
	defer host.mu.Unlock()
	for _, live := range host.calls {
		if entry == "" || live.scope.Entry == entry {
			live.cancel()
		}
	}
	for id, state := range host.entries {
		if entry == "" || id == entry {
			state.pool.close()
		}
	}
	if deleted {
		delete(host.entries, entry)
		host.deletions++
	}
}

func (host *Host) Enable(entry, template string) {
	host.mu.Lock()
	defer host.mu.Unlock()
	if state := host.entries[entry]; state != nil {
		delete(state.suspended, template)
	}
}

func (process *Process) scope(entry Entry, purpose string) Scope {
	return Scope{process.host.instance, process.host.generation, process.id, entry.ID, entry.Revision, rand.Text(), purpose}
}

func (access Access) permits(scope Scope) bool {
	return access.Placed && access.Serve && !access.Restricted && access.Revision == scope.Revision && scope.Revision != 0
}

func (process *Process) begin(parent context.Context, entry Entry, purpose string) (*call, error) {
	host := process.host
	scope := process.scope(entry, purpose)
	if (purpose != "models" && purpose != "status") || !entryID.MatchString(entry.ID) || len(entry.Templates) > 8 {
		return nil, ErrDenied
	}
	templates := map[string]approved{}
	for _, template := range entry.Templates {
		item, err := entry.Destination.approve(template)
		if _, exists := templates[template.ID]; err != nil || exists {
			return nil, ErrDenied
		}
		templates[template.ID] = item
	}
	host.mu.Lock()
	// A deletion during the policy lookup must not resurrect the retired entry.
	for {
		version := host.deletions
		host.mu.Unlock()
		if !host.policy.Access(scope, [32]byte{}).permits(scope) {
			return nil, ErrDenied
		}
		host.mu.Lock()
		if version == host.deletions {
			break
		}
	}
	defer host.mu.Unlock()
	if len(host.calls) >= broker.Slots {
		return nil, ErrLimited
	}
	state := host.entries[entry.ID]
	if state == nil {
		if len(host.entries) >= 64 {
			return nil, ErrLimited
		}
		state = &entryState{tokens: 10, updated: time.Now(), suspended: map[string]bool{}}
		host.entries[entry.ID] = state
	}
	ctx, cancel := context.WithCancel(parent)
	live := &call{scope, process, state, entry.Destination, templates, ctx, cancel}
	host.calls[scope.Call] = live
	return live, nil
}

func (live *call) end() {
	live.cancel()
	host := live.process.host
	host.mu.Lock()
	defer host.mu.Unlock()
	delete(host.calls, live.scope.Call)
}

type fetchRequest struct {
	Context  string            `json:"context"`
	Template string            `json:"template"`
	Vars     map[string]string `json:"vars"`
}

func (live *call) allowed(item approved) bool {
	host := live.process.host
	access := host.policy.Access(live.scope, item.digest)
	host.mu.Lock()
	defer host.mu.Unlock()
	return live.ctx.Err() == nil && len(live.state.suspended) < 8 && !live.state.suspended[item.template.ID] && access.permits(live.scope) && access.Fetch && (!live.destination.local || access.Private)
}

func (host *Host) admit(live *call) bool {
	host.mu.Lock()
	defer host.mu.Unlock()
	state := live.state
	now := time.Now()
	state.tokens = min(10, state.tokens+now.Sub(state.updated).Minutes())
	state.updated = now
	if live.ctx.Err() != nil || host.active >= 4 || state.tokens < 1 || now.Sub(state.history[state.cursor]) < time.Hour {
		return false
	}
	state.tokens--
	state.history[state.cursor] = now
	state.cursor = (state.cursor + 1) % len(state.history)
	host.active++
	return true
}

func (process *Process) fetch(parent context.Context, request fetchRequest) (FetchResult, error) {
	if parent.Err() != nil {
		return FetchResult{}, ErrDenied
	}
	host := process.host
	host.mu.Lock()
	live := host.calls[request.Context]
	host.mu.Unlock()
	if live == nil || live.process != process {
		return FetchResult{}, ErrDenied
	}
	item, ok := live.templates[request.Template]
	if !ok || item.template.Purpose != live.scope.Purpose || !live.allowed(item) {
		return FetchResult{}, ErrDenied
	}
	if !host.admit(live) {
		return FetchResult{}, ErrLimited
	}
	defer func() { host.mu.Lock(); host.active--; host.mu.Unlock() }()
	ctx, cancel := context.WithTimeout(live.ctx, 30*time.Second)
	defer cancel()
	stop := context.AfterFunc(parent, cancel)
	defer stop()
	var key string
	if item.template.Credential {
		if host.policy.Secret == nil || host.policy.Audit == nil {
			return FetchResult{}, ErrDenied
		}
		value, err := host.policy.Secret(ctx, live.scope)
		if err != nil || !valid(value, 8192) {
			return FetchResult{}, ErrDenied
		}
		key = value
		host.Stderr.mu.Lock()
		host.Stderr.add(key)
		host.Stderr.mu.Unlock()
	}
	result, err := live.state.pool.fetch(ctx, net.DefaultResolver.LookupNetIP, live.destination, item, request.Vars, key, func() bool { return live.allowed(item) })
	if err == ErrReflected {
		host.mu.Lock()
		if len(live.state.suspended) < 8 {
			live.state.suspended[item.template.ID] = true
		}
		host.mu.Unlock()
		host.policy.Audit(Audit{"PROVIDER_CREDENTIAL_REFLECTED", live.scope.Entry, hex.EncodeToString(item.digest[:])})
	}
	return result, err
}

func (process *Process) handle(ctx context.Context, method broker.Method, params json.RawMessage, notification bool) (json.RawMessage, string) {
	if method == "host/provider.changed" && notification {
		process.changed(params)
		return nil, ""
	}
	var request fetchRequest
	if notification || method != "host/egress.fetch" || !strict(params, &request, 8<<10) || len(request.Vars) > 4 {
		return nil, "denied"
	}
	result, err := process.fetch(ctx, request)
	switch err {
	case nil:
		raw, _ := json.Marshal(result)
		return raw, ""
	case ErrReflected, ErrLimited:
		return nil, err.Error()
	case ErrResponse:
		return nil, "bad_response"
	case ErrUnreachable:
		return nil, "unreachable"
	default:
		return nil, "denied"
	}
}
