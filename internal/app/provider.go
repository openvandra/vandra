package app

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	providers         = "providers"
	maxProviders      = 32
	maxProviderName   = 64
	maxBaseURL        = 512
	maxSecret         = 8 << 10
	maxProviderModels = 32
	maxProviderModel  = 128
	// hintFrom is the shortest secret whose end is shown: four of at least
	// sixteen characters say which key it is and little of it.
	hintFrom = 16
	// noKeySecret is the key file of an endpoint that takes none: agents
	// insist on a key, which a server taking none ignores.
	noKeySecret = "no-key"
)

// Provided is an Agent whose sessions can have their models run by a
// provider the user gave Vandra, instead of where its configuration says.
type Provided interface {
	// ProviderDialects lists the model API dialects, by the catalog's
	// names, it can reach an endpoint through, the one it prefers first.
	ProviderDialects() []string
	// ClaudeAccount says it can run on a Claude subscription account.
	ClaudeAccount() bool
}

// Provider is the provider a turn is to use.
type Provider struct {
	// ID is Vandra's, stable while the provider exists.
	ID   string
	Name string
	Kind apppb.ProviderKind
	// Dialect is the one the agent reaches an endpoint through, of those
	// it lists in ProviderDialects.
	Dialect string
	// BaseURL is an endpoint's, for Dialect, as its target resolves.
	BaseURL string
	// CatalogProvider is the model catalog's id of the provider an
	// endpoint's target names; empty for a relay, an account or a bridge.
	CatalogProvider string
	// SecretFile holds the key or token alone, readable only by the user.
	// Agents hand its path on rather than its content where they can.
	SecretFile string
	// Models are the models it offers; none is the agent's own choice.
	Models []string
	// ContextWindow is the window, in tokens, of the model answering,
	// where known, as a bridge's engine tells it: the agent is to compact
	// within it.
	ContextWindow int64
	// Bridged says the endpoint is a bridge, whose requests leave from
	// another Node: the agent is to send nothing else from this one it can
	// keep from sending, such as telemetry.
	Bridged bool
}

// keyFile is where provider p's key is kept, outside the entity store,
// which every paired device can read: a file written anew for each new
// key and named in p, so that a save that does not commit leaves p the key
// it had, and the file an agent is given never changes under it. A row
// naming none keeps its key in a file named for it alone.
func (a *App) keyFile(p *apppb.Provider) string {
	name := p.GetId()
	if v := p.GetKeyVersion(); v != "" {
		name += "." + v
	}
	return filepath.Join(a.Secrets, name)
}

func loadProvider(tx state.Tx, id string) (*apppb.Provider, error) {
	b, ok, err := tx.Get(providers, id)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &state.Rejection{Code: "not_found", Message: "no provider " + id}
	}
	p := &apppb.Provider{}
	return p, proto.Unmarshal(b, p)
}

// provider resolves session s's provider, nil for the agent's own, or
// says it is gone.
func (a *App) provider(tx state.Tx, s *apppb.Session) (_ *Provider, gone bool, _ error) {
	id := s.GetProvider()
	if id == "" {
		return nil, false, nil
	}
	id, err := movedProvider(tx, id)
	if err != nil {
		return nil, false, err
	}
	s.Provider = id
	p, err := loadProvider(tx, id)
	if isNotFound(err) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	d, ok := a.dialectFor(s.GetAgent(), p)
	if !ok {
		return nil, true, nil
	}
	if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		base, err := a.bridgeBase(p.GetId(), d)
		if err != nil {
			return nil, false, err
		}
		// The session's own key, which tells the engine whom it answers.
		key, err := a.sessionBridgeKey(p, s.GetId())
		if err != nil {
			return nil, false, err
		}
		// To the agent, a bridge is an endpoint on this Node.
		return &Provider{ID: p.GetId(), Name: p.GetName(), Kind: apppb.ProviderKind_PROVIDER_KIND_ENDPOINT, Dialect: d, BaseURL: base, SecretFile: key,
			ContextWindow: a.bridgeWindow(p.GetId()), Bridged: true}, false, nil
	}
	out, err := a.reached(p, d)
	return out, false, err
}

// reached is p as an agent reaching it through dialect d uses it.
func (a *App) reached(p *apppb.Provider, d string) (*Provider, error) {
	out := &Provider{ID: p.GetId(), Name: p.GetName(), Kind: p.GetKind(), Dialect: d, SecretFile: a.keyFile(p), Models: modelsFor(p, d)}
	if p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
		return out, nil
	}
	u, err := resolveTarget(p.GetTarget(), []string{d})
	if err != nil {
		return nil, targetRejection(err)
	}
	r, err := u.Dialect(d)
	if err != nil {
		return nil, targetRejection(err)
	}
	out.BaseURL, out.CatalogProvider = r.BaseURL, p.GetTarget().GetCatalog().GetProvider()
	return out, nil
}

// modelsFor are the models p offers through dialect d: those chosen, else
// those listed for it.
func modelsFor(p *apppb.Provider, d string) []string {
	if chosen := p.GetModels()[d].GetIds(); len(chosen) > 0 {
		return chosen
	}
	return p.GetListed()[d].GetIds()
}

// dialects lists the provider dialects agent id can use, of those this
// Node can resolve.
func (a *App) dialects(id string) []string {
	p, ok := as[Provided](a.agent(id))
	if !ok {
		return nil
	}
	var out []string
	for _, d := range p.ProviderDialects() {
		if knownDialect(d) && !slices.Contains(out, d) && len(out) < maxDialects {
			out = append(out, d)
		}
	}
	return out
}

// claudeAccount says whether agent id can use a Claude account.
func (a *App) claudeAccount(id string) bool {
	p, ok := as[Provided](a.agent(id))
	return ok && p.ClaudeAccount()
}

// bridgeDialects are those a bridge's fronts speak.
var bridgeDialects = []string{"anthropic.messages", "openai.responses"}

// dialectFor is the dialect agent reaches p through, the one it prefers
// of those p serves; empty for an account.
func (a *App) dialectFor(agent string, p *apppb.Provider) (string, bool) {
	served := p.GetDialects()
	switch p.GetKind() {
	case apppb.ProviderKind_PROVIDER_KIND_ACCOUNT:
		return "", a.claudeAccount(agent)
	case apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
		served = bridgeDialects
	}
	for _, d := range a.dialects(agent) {
		if slices.Contains(served, d) {
			return d, true
		}
	}
	return "", false
}

// saveProvider saves a device's change, stamped after the row it changes
// and any removal it clears, whatever this Node's clock says: another
// Node whose clock is ahead may have stamped them, and the Network's
// Nodes keep the newest.
func (a *App) saveProvider(tx state.Tx, m *apppb.SaveProvider) error {
	if m.GetMovedFrom() != "" {
		return a.moveProvider(tx, m)
	}
	at := time.Now().UnixMilli()
	var newest int64
	old, err := loadProvider(tx, m.GetId())
	switch {
	case err == nil:
		newest = old.GetUpdatedMs()
	case !isNotFound(err):
		return err
	}
	r, err := loadRemoved(tx, m.GetId())
	if err != nil {
		return err
	}
	if r != nil {
		newest = max(newest, r.GetAtMs())
	}
	if newest == math.MaxInt64 {
		return invalid("provider revision is out of range")
	}
	return a.saveProviderAt(tx, m, max(at, newest+1))
}

// saveProviderAt saves m as changed at at: now for a device's change, the
// time it changed on its Node for a shared provider taken from another.
func (a *App) saveProviderAt(tx state.Tx, m *apppb.SaveProvider, at int64) error {
	if !validProviderTime(at) {
		return invalid("provider revision is out of range")
	}
	if a.Secrets == "" {
		return invalid("this Node keeps no providers")
	}
	if !validID(m.GetId()) {
		return invalid("provider id must be 26 lowercase base32 characters")
	}
	if src := m.GetMoveSource(); src != nil {
		if !validID(src.GetId()) || src.GetId() == m.GetId() || !validNodeID(src.GetNode()) || src.GetRevision() == nil || !validProviderTime(src.GetRevision().GetUpdatedMs()) || len(src.GetRevision().GetKeyVersion()) > 64 {
			return invalid("invalid provider move source")
		}
	}
	name := strings.TrimSpace(m.GetName())
	if name == "" || len(name) > maxProviderName || !printable(name) {
		return invalid("a provider needs a name of at most 64 bytes")
	}
	var target *apppb.ProviderTarget
	var dialects []string
	switch m.GetKind() {
	case apppb.ProviderKind_PROVIDER_KIND_ENDPOINT:
		var err error
		if target, err = checkTarget(m.GetTarget()); err != nil {
			return err
		}
		if dialects, err = providerDialects(m.GetDialects()); err != nil {
			return err
		}
		if _, err := resolveTarget(target, dialects); err != nil {
			return targetRejection(err)
		}
	case apppb.ProviderKind_PROVIDER_KIND_ACCOUNT:
		if m.GetTarget() != nil || len(m.GetDialects()) > 0 {
			return invalid("an account has no target")
		}
	case apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
		if m.GetTarget() != nil || len(m.GetDialects()) > 0 || m.GetSecret() != "" {
			return invalid("a bridge has no target and no key")
		}
		if m.GetLocal() {
			return invalid("a bridge is always this Node's alone")
		}
		if !validNodeID(m.GetNode()) || !validAgentID(m.GetEngine()) {
			return invalid("a bridge needs a Node and an agent")
		}
		if m.GetEngineProvider() != "" && !validID(m.GetEngineProvider()) {
			return invalid("provider id must be 26 lowercase base32 characters")
		}
	default:
		return invalid("unknown kind of provider")
	}
	secret, err := keyOf(m, target)
	if err != nil {
		return err
	}
	models := map[string]*apppb.ModelIds{}
	for d, ids := range m.GetModels() {
		if !slices.Contains(dialects, d) {
			return invalid("models are offered through a dialect the provider is used through")
		}
		list, err := providerModels(ids.GetIds())
		if err != nil {
			return err
		}
		if len(list) > 0 {
			models[d] = &apppb.ModelIds{Ids: list}
		}
	}
	if len(models) == 0 {
		models = nil
	}
	old, err := loadProvider(tx, m.GetId())
	switch {
	case isNotFound(err):
		old = nil
	case err != nil:
		return err
	case m.GetMoveSource() != nil:
		return invalid("a move source is only accepted for a new provider")
	case old.GetKind() != m.GetKind() && secret == "" && m.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
		return invalid("a provider changing kind needs its new secret")
	case old.GetNoKey() && !m.GetNoKey() && secret == "" && m.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE:
		return invalid("a provider taking a key needs it")
	}
	if m.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE && (old == nil || old.GetKind() != m.GetKind()) {
		// What the agents using it show this Node, which makes it up.
		secret = newBridgeKey()
	}
	if len(secret) > maxSecret || strings.ContainsFunc(secret, unicode.IsControl) || strings.TrimSpace(secret) != secret {
		return invalid("the key must be one line of at most 8 KiB")
	}
	hint, version := old.GetKeyHint(), old.GetKeyVersion()
	keyChanged := false
	switch {
	case secret != "":
		var was []byte
		if old != nil {
			was, _ = os.ReadFile(a.keyFile(old))
		}
		keyChanged = !bytes.Equal(was, []byte(secret))
		if old == nil && a.providerCount() >= maxProviders {
			return invalid("a Node keeps at most 32 providers")
		}
		if keyChanged {
			// Beside the key the row names until this commits; the one
			// it replaces, or this if it does not commit, is removed after.
			version = newKeyVersion()
			if err := a.writeKey(m.GetId(), version, secret); err != nil {
				return err
			}
			signal(a.keysChanged)
			if err := keyWritten(); err != nil {
				return err
			}
		}
		hint = ""
		if len(secret) >= hintFrom && m.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
			hint = "…" + secret[len(secret)-4:]
		}
	case old == nil:
		return invalid("a new provider needs its key")
	}
	row := &apppb.Provider{Id: m.GetId(), Name: name, Kind: m.GetKind(), Target: target, Dialects: dialects,
		KeyHint: hint, KeyVersion: version, Models: models, UpdatedMs: at, Node: m.GetNode(), Engine: m.GetEngine(), EngineProvider: m.GetEngineProvider(), Local: m.GetLocal(),
		NoKey: m.GetNoKey(), MoveSource: m.GetMoveSource()}
	if row.GetMoveSource() == nil {
		row.MoveSource = old.GetMoveSource()
	}
	if m.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT {
		a.keepListed(row, old, keyChanged)
		a.setFamilies(row)
	}
	b, err := proto.Marshal(row)
	if err != nil {
		return err
	}
	if m.GetKind() != apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
		if err := tx.Delete(limits, m.GetId()); err != nil {
			return err
		}
	}
	switch {
	case networkShared(row):
		if err := tx.Delete(providerRemoved, m.GetId()); err != nil {
			return err
		}
		signal(a.providersChanged)
	case old != nil && networkShared(old):
		// No longer shared: to the other Nodes it is as if removed, and
		// they drop their copies; this Node keeps its own.
		if err := putRemoved(tx, m.GetId(), removedAt(old, at)); err != nil {
			return err
		}
		signal(a.providersChanged)
	}
	if row.GetMoveSource() != nil {
		signal(a.providerCleanup)
	}
	return tx.Put(providers, m.GetId(), b)
}

func (a *App) deleteProvider(tx state.Tx, m *apppb.DeleteProvider) error {
	p, err := loadProvider(tx, m.GetId())
	if err != nil {
		return err
	}
	if err := checkProviderRevision(p, m.GetExpected()); err != nil {
		return err
	}

	if networkShared(p) {
		if err := putRemoved(tx, m.GetId(), removedAt(p, time.Now().UnixMilli())); err != nil {
			return err
		}
		signal(a.providersChanged)
	}
	return a.removeProvider(tx, m.GetId())
}

func checkProviderRevision(p *apppb.Provider, expected *apppb.ProviderRevision) error {
	if expected == nil || expected.GetUpdatedMs() != p.GetUpdatedMs() || expected.GetKeyVersion() != p.GetKeyVersion() {
		return &state.Rejection{Code: "conflict", Message: "the provider changed; refresh before removing it"}
	}
	return nil
}

// removedAt is when a shared provider p removed at at counts as removed:
// no older than p, which a clock behind the one that stamped p would
// otherwise leave standing, and so bring back.
func removedAt(p *apppb.Provider, at int64) int64 { return max(at, p.GetUpdatedMs()) }

// removeProvider removes provider id, its secret and its limit.
func (a *App) removeProvider(tx state.Tx, id string) error {
	if err := forgetProviderMoves(tx, id); err != nil {
		return err
	}
	if err := a.dropKeys(id); err != nil {
		return err
	}
	if err := tx.Delete(limits, id); err != nil {
		return err
	}
	return tx.Delete(providers, id)
}

// keyOf is the secret m saves: the one given, or for an endpoint taking
// no key, which only a manual target can be, noKeySecret.
func keyOf(m *apppb.SaveProvider, target *apppb.ProviderTarget) (string, error) {
	if !m.GetNoKey() {
		return m.GetSecret(), nil
	}
	if target.GetManual() == nil {
		return "", invalid("only a relay or a local server takes no key")
	}
	// A shared one comes from another Node with the key file it keeps.
	if s := m.GetSecret(); s != "" && s != noKeySecret {
		return "", invalid("a provider taking no key is saved without one")
	}
	return noKeySecret, nil
}

func providerModels(in []string) ([]string, error) {
	if len(in) > maxProviderModels {
		return nil, invalid("a provider offers at most 32 models")
	}
	var out []string
	for _, m := range in {
		if !validModel(m) {
			return nil, invalid("a model id is up to 128 letters, digits and . _ - : / @ [ ]")
		}
		if !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out, nil
}

func validModel(m string) bool {
	return m != "" && len(m) <= maxProviderModel && !strings.ContainsFunc(m, func(r rune) bool { return !modelRune(r) })
}

func modelRune(r rune) bool {
	return r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r) || strings.ContainsRune("._-:/@[]", r))
}

func printable(s string) bool { return !strings.ContainsFunc(s, unicode.IsControl) }
