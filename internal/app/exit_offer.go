package app

import (
	"slices"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// exitOffers holds, by Exit id, what each Exit lends as the Network last
// learned it: one record per Exit, shared among the Network's Nodes with
// the Exit itself, so that one Node asks the Exit for all.
const exitOffers = "exit-engines"

const (
	// maxExitListing bounds an Exit's listing as it arrives.
	maxExitListing = 256 << 10
	// maxExitModels bounds each list of models an Exit names.
	maxExitModels = 256
	// maxExitWindow bounds a context window an Exit names, in tokens.
	maxExitWindow = 1 << 40
)

func loadExitOffer(tx state.Tx, id string) (*apppb.ExitEngines, error) {
	b, ok, err := tx.Get(exitOffers, id)
	if err != nil || !ok {
		return nil, err
	}
	rec := &apppb.ExitEngines{}
	if err := proto.Unmarshal(b, rec); err != nil {
		return nil, err
	}
	return rec, nil
}

// checkExitEngines is what this Network takes of an Exit's listing, which
// is another person's: a bounded list of agents that lend no bridge, and
// of its plan limits only those of what it lends, each window an agent
// lending it saw. Rows of limits otherwise are dropped, not the listing.
func checkExitEngines(in *apppb.Engines, now time.Time) (*apppb.Engines, error) {
	if len(in.GetEngines()) > maxExitEntries {
		return nil, invalid("invalid Exit engines")
	}
	out := &apppb.Engines{Engines: in.GetEngines(), ReportsLimits: in.GetReportsLimits()}
	lenders := map[string][]string{}
	for _, e := range in.GetEngines() {
		if !validAgentID(e.GetAgent()) || len(e.GetName()) > maxProviderName || !printable(e.GetName()) ||
			!exitModels(e.GetModels()) || !exitModels(e.GetCatalog()) || len(e.GetProviders()) > maxExitEntries {
			return nil, invalid("invalid Exit engines")
		}
		if e.GetOwn() {
			lenders["home:"+e.Agent] = append(lenders["home:"+e.Agent], e.Agent)
		}
		// Windows it cannot vouch for are dropped, not the listing.
		e.Windows = slices.DeleteFunc(slices.Clone(e.GetWindows()), func(w *apppb.EngineWindow) bool {
			return w.GetWindow() <= 0 || w.GetWindow() > maxExitWindow || w.GetProvider() != "" && !validID(w.GetProvider()) || w.GetModel() != "" && !validModel(w.GetModel())
		})
		if len(e.Windows) > maxExitModels {
			e.Windows = e.Windows[:maxExitModels]
		}
		for _, p := range e.GetProviders() {
			if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE || isLocalAgentAccount(p.GetKind()) {
				return nil, invalid("Exit offered a bridge or local agent account")
			}
			if !validID(p.GetId()) || len(p.GetName()) > maxProviderName || !printable(p.GetName()) || len(p.GetModels()) > maxExitModels || slices.ContainsFunc(p.GetModels(), func(m string) bool { return !validModel(m) }) {
				return nil, invalid("invalid Exit engines")
			}
			if p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT {
				lenders[p.Id] = append(lenders[p.Id], e.Agent)
			}
		}
	}
	latest := now.Add(maxRelaySkew).UnixMilli()
	for _, row := range in.GetLimits() {
		agents, lent := lenders[row.GetProvider()]
		if len(out.Limits) == maxExitEntries || !lent || !validLimits(row.GetWindows()) || slices.ContainsFunc(out.Limits, func(r *apppb.ProviderLimits) bool { return r.Provider == row.GetProvider() }) {
			continue
		}
		if slices.ContainsFunc(row.GetWindows(), func(w *apppb.LimitWindow) bool {
			return !slices.Contains(agents, w.GetAgent()) || w.GetObservedAtMs() < 0 || w.GetObservedAtMs() > latest
		}) {
			continue
		}
		out.Limits = append(out.Limits, row)
	}
	return out, nil
}

func exitModels(list []*apppb.Model) bool {
	return len(list) <= maxExitModels && !slices.ContainsFunc(list, func(m *apppb.Model) bool {
		return m.GetId() != "" && !validModel(m.GetId()) || len(m.GetEfforts()) > maxExitModels
	})
}

// checkSharedExitOffer checks a record of Exit id as another Node of the
// Network gives it: the listing in it came from the Exit.
func checkSharedExitOffer(id string, rec *apppb.ExitEngines, now time.Time) (*apppb.ExitEngines, error) {
	latest := now.Add(maxRelaySkew).UnixMilli()
	if rec.GetExitId() != id || rec.GetFetchedMs() < 0 || rec.GetFetchedMs() > latest || rec.GetTriedMs() < 0 || rec.GetTriedMs() > latest || (rec.GetFetchedMs() == 0) != (rec.GetEngines() == nil) {
		return nil, invalid("invalid shared Exit engines")
	}
	out := &apppb.ExitEngines{ExitId: id, FetchedMs: rec.FetchedMs, TriedMs: rec.TriedMs}
	if rec.Engines != nil {
		engines, err := checkExitEngines(rec.Engines, now)
		if err != nil {
			return nil, err
		}
		out.Engines = engines
	}
	return out, nil
}

// mergeExitOffer keeps of theirs and Exit id's own record the latest
// listing and the latest attempt.
func mergeExitOffer(tx state.Tx, theirs *apppb.ExitEngines) error {
	mine, err := loadExitOffer(tx, theirs.ExitId)
	if err != nil {
		return err
	}
	if mine == nil {
		mine = &apppb.ExitEngines{ExitId: theirs.ExitId}
	}
	changed := false
	if theirs.FetchedMs > mine.FetchedMs {
		mine.Engines, mine.FetchedMs, changed = theirs.Engines, theirs.FetchedMs, true
	}
	if theirs.TriedMs > mine.TriedMs {
		mine.TriedMs, changed = theirs.TriedMs, true
	}
	if !changed {
		return nil
	}
	return putMessage(tx, exitOffers, mine.ExitId, mine)
}

// exitOffered is what Exit bridge p offers, as the Exit last listed it:
// its agent's own sign-in's models, or its provider's ids; not known
// until listed.
func exitOffered(tx state.Tx, p *apppb.Provider) (list []*apppb.Model, known bool, _ error) {
	rec, err := loadExitOffer(tx, p.GetExitId())
	if err != nil || rec == nil {
		return nil, false, err
	}
	list, known = engineOffered(rec.GetEngines(), p)
	return list, known, nil
}

// engineOffered keeps bare provider ids bare: a catalog describes the
// agent's own sign-in and cannot vouch for a provider's effort choices.
func engineOffered(engines *apppb.Engines, p *apppb.Provider) ([]*apppb.Model, bool) {
	i := slices.IndexFunc(engines.GetEngines(), func(e *apppb.Engine) bool { return e.GetAgent() == p.GetEngine() })
	if i < 0 {
		return nil, false
	}
	e := engines.GetEngines()[i]
	if p.GetEngineProvider() == "" {
		return e.GetModels(), true
	}
	j := slices.IndexFunc(e.GetProviders(), func(x *apppb.EngineProvider) bool { return x.GetId() == p.GetEngineProvider() })
	if j < 0 {
		return nil, false
	}
	var list []*apppb.Model
	ids := e.GetProviders()[j].GetModels()
	if len(ids) == 0 {
		// A provider with no explicit ids inherits the answering catalog's
		// names, but makes no claim about its effort settings.
		catalog := e.GetCatalog()
		if len(catalog) == 0 {
			catalog = e.GetModels()
		}
		for _, m := range catalog {
			if m.GetId() != "" {
				list = append(list, &apppb.Model{Id: m.GetId(), Resolved: m.GetResolved()})
			}
		}
	} else {
		for _, id := range ids {
			list = append(list, &apppb.Model{Id: id})
		}
	}
	return list, true
}

// exitRank is where this Node stands among the Network's Nodes to ask
// Exit id: an order of its own for each Exit, so that the asking spreads.
func exitRank(id, self string, others []string) int {
	mine := exitRankKey(id, self)
	rank := 0
	for _, o := range others {
		if exitRankKey(id, o) < mine {
			rank++
		}
	}
	return rank
}

func exitRankKey(id, node string) string {
	return exitProviderID(id, "rank", strings.ToLower(node))
}

// exitWindow is the context window Exit bridge p's model has, as the Exit
// listed it; 0 if not known.
func exitWindow(tx state.Tx, p *apppb.Provider, model string) (int64, error) {
	rec, err := loadExitOffer(tx, p.GetExitId())
	if err != nil || rec == nil {
		return 0, err
	}
	for _, e := range rec.GetEngines().GetEngines() {
		if e.GetAgent() != p.GetEngine() {
			continue
		}
		for _, w := range e.GetWindows() {
			if w.GetProvider() == p.GetEngineProvider() && w.GetModel() == model {
				return w.GetWindow(), nil
			}
		}
	}
	return 0, nil
}
