package app

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
)

const poolStoreKey = "provider-pools"

// Policies are local to the Node. A binding survives replacement of a member.
type providerPool struct {
	Revision uint64   `json:"revision"`
	Name     string   `json:"name"`
	Agent    string   `json:"agent"`
	Members  []string `json:"members"`
	Policy   string   `json:"policy"`
}
type poolBinding struct {
	Destination string `json:"destination,omitempty"`
	Pool        string `json:"pool"`
	Model       string `json:"model"`
	Revision    uint64 `json:"revision"`
}
type poolStore struct {
	Revision uint64                  `json:"revision"`
	Pools    map[string]providerPool `json:"pools"`
	Sessions map[string]poolBinding  `json:"sessions"`
}

// The control socket authenticates the local OS user, not an individual
// process running as that user. No caller-supplied identity is trusted.
type poolChange struct {
	At       int64    `json:"at_ms"`
	UID      int      `json:"control_uid"`
	Action   string   `json:"action"`
	Pool     string   `json:"pool"`
	Policy   string   `json:"policy"`
	Members  []string `json:"members"`
	Sessions []string `json:"sessions"`
}

func (db poolStore) auditChange(tx state.Tx, action string, p providerPool, sessions []string) error {
	slices.Sort(sessions)
	event := poolChange{time.Now().UnixMilli(), os.Geteuid(), action, p.Name, p.Policy, p.Members, sessions}
	b, err := json.Marshal(event)
	if err != nil {
		return err
	}
	// Keep the last 128 local changes, atomically with the policy.
	return tx.Put(sharePrivate, "pool-change/"+turnID(int64(db.Revision%128)), b)
}

func readPools(tx state.Tx) (poolStore, error) {
	var db poolStore
	b, ok, err := tx.Get(sharePrivate, poolStoreKey)
	if err != nil {
		return db, err
	}
	if !ok {
		return poolStore{Pools: make(map[string]providerPool), Sessions: make(map[string]poolBinding)}, nil
	}
	err = json.Unmarshal(b, &db)
	return db, err
}

func (a *App) poolControl(ctx context.Context, raw string) (string, error) {
	var req struct {
		Action, Pool, Agent, Policy, Session, Model string
		Members                                     []string
	}
	if len(raw) > 8192 || json.Unmarshal([]byte(raw), &req) != nil {
		return "", errors.New("invalid provider pool request")
	}
	var result any
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		db, err := readPools(tx)
		if err != nil {
			return err
		}
		p, exists := db.Pools[req.Pool]
		var affected []string
		next := db.Revision + 1
		switch req.Action {
		case "list":
			result = db
			return nil
		case "set":
			if !validAgentID(req.Pool) || !validAgentID(req.Agent) || len(req.Members) == 0 || len(req.Members) > maxProviders || (req.Policy != "ordered" && req.Policy != "remaining") {
				return errors.New("specify a pool, agent, ordered or remaining policy and 1-32 members")
			}
			if !exists && len(db.Pools) >= 32 {
				return errors.New("too many pools")
			}
			if exists && p.Agent != req.Agent {
				return errors.New("a pool cannot change agent")
			}
			for id, binding := range db.Sessions {
				if binding.Pool == req.Pool {
					affected = append(affected, id)
				}
			}
			for i, id := range req.Members {
				if len(affected) > 0 && !slices.Contains(p.Members, id) {
					return errors.New("unbind sessions before adding a pool destination")
				}
				if slices.Contains(req.Members[:i], id) {
					return errors.New("duplicate pool member")
				}
				if id != "own" {
					row, err := loadProvider(tx, id)
					if err != nil {
						return err
					}
					if _, ok := a.dialectFor(req.Agent, row); !ok || !poolProvider(row) {
						return errors.New("pool requires a compatible endpoint or account")
					}
				}
			}
			p = providerPool{next, req.Pool, req.Agent, req.Members, req.Policy}
			db.Pools[req.Pool] = p
			result = p
		case "remove":
			if !exists {
				return errors.New("unknown pool")
			}
			for _, b := range db.Sessions {
				if b.Pool == req.Pool {
					return errors.New("unbind sessions before removing a pool")
				}
			}
			delete(db.Pools, req.Pool)
			result = req.Pool
		case "unbind":
			binding, ok := db.Sessions[req.Session]
			if !ok {
				return errors.New("session has no pool binding")
			}
			p = db.Pools[binding.Pool]
			affected = []string{req.Session}
			delete(db.Sessions, req.Session)
			result = req.Session
		case "bind":
			if !exists {
				return errors.New("unknown pool")
			}
			s, err := loadSession(tx, req.Session)
			if err != nil {
				return err
			}
			if s.GetAgent() != p.Agent || s.GetRouter() != "" || s.GetElsewhere() != nil || s.GetNativeTerminal() {
				return errors.New("pool requires a local session of the same agent without a router")
			}
			for _, member := range p.Members {
				if member != "own" && member != s.GetProvider() {
					return errors.New("pool can only use the current provider and native sign-in")
				}
			}
			if s.GetProvider() != "" {
				row, err := loadProvider(tx, s.GetProvider())
				if err != nil && !isNotFound(err) {
					return err
				}
				if row.GetKind() == apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
					return errors.New("cannot replace a bridge with a pool")
				}
			}
			if _, ok := db.Sessions[req.Session]; !ok && len(db.Sessions) >= 1024 {
				return errors.New("too many pool bindings")
			}
			model := req.Model
			if model == "" {
				model = s.GetModel()
			}
			routes, err := a.poolMembers(tx, p)
			if err != nil {
				return err
			}
			canonical, err := poolModel(routes, model)
			if err != nil {
				return err
			}
			affected = []string{req.Session}
			binding := poolBinding{Pool: req.Pool, Model: canonical, Revision: next}
			for _, route := range routes {
				if route.ID != "own" {
					if route.destination == "" {
						return errors.New("pool destination is unavailable")
					}
					binding.Destination = route.destination
				}
			}
			db.Sessions[req.Session] = binding
			result = db.Sessions[req.Session]
		case "status":
			if req.Pool == "" {
				status := make(map[string][]poolMember, len(db.Pools))
				for name, pool := range db.Pools {
					members, err := a.poolMembers(tx, pool)
					if err != nil {
						return err
					}
					for i := range members {
						members[i].Models = nil
					}
					status[name] = members
				}
				result = status
				return nil
			}
			if !exists {
				return errors.New("unknown pool")
			}
			result, err = a.poolMembers(tx, p)
			return err
		default:
			return errors.New("unknown pool action")
		}
		db.Revision = next
		if err := db.auditChange(tx, req.Action, p, affected); err != nil {
			return err
		}
		b, err := json.Marshal(db)
		if err != nil {
			return err
		}
		return tx.Put(sharePrivate, poolStoreKey, b)
	})
	return asJSON(result, err)
}
