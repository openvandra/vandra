package app

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

type poolMember struct {
	destination string
	ID          string         `json:"id"`
	Models      []*apppb.Model `json:"models,omitempty"`
	Status      string         `json:"status"`
	Remaining   *float64       `json:"remaining,omitempty"`
	Reset       int64          `json:"reset_ms,omitempty"`
}

// A provider id can survive a change of endpoint. Keep a comparison value
// for the authorized destination without copying the URL into session state.
func poolDestination(p *Provider) string {
	if p == nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(p.ID+"\x00"+p.Kind.String()+"\x00"+p.Dialect+"\x00"+p.BaseURL)))
}

func poolModel(routes []poolMember, name string) (string, error) {
	var ids, aliases []string
	for _, r := range routes {
		for _, m := range r.Models {
			id := m.GetId()
			if id == "" {
				continue
			}
			if name == id {
				return id, nil
			}
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
			if name != "" && strings.EqualFold(m.GetName(), name) && !slices.Contains(aliases, id) {
				aliases = append(aliases, id)
			}
		}
	}
	if len(aliases) == 1 {
		return aliases[0], nil
	}
	if len(ids) == 0 {
		return "", errors.New("no advertised pool models")
	}
	return "", errors.New("unknown or ambiguous model, choose one of " + strings.Join(ids, ", "))
}

// Native sign-in and existing providers already expose model and quota data.
// Absence of an observation is not evidence of a full allowance.
func (a *App) poolMembers(tx state.Tx, p providerPool) ([]poolMember, error) {
	var list []poolMember
	for _, id := range p.Members {
		r := poolMember{ID: id, Status: "unknown"}
		key := id
		if id == "own" {
			key = "home:" + p.Agent
			off, err := ownOff(tx, p.Agent)
			if err != nil {
				return nil, err
			}
			if off {
				r.Status = "disabled"
			}
			a.mu.Lock()
			r.Models = slices.Clone(a.models[p.Agent])
			a.mu.Unlock()
		} else {
			row, err := loadProvider(tx, id)
			if err != nil && !isNotFound(err) {
				return nil, err
			}
			if !poolProvider(row) {
				r.Status = "unavailable"
			} else if d, ok := a.dialectFor(p.Agent, row); ok {
				resolved, err := a.reached(row, d)
				if err != nil {
					return nil, err
				}
				r.destination = poolDestination(resolved)
				r.Models, _, err = a.providerModels(tx, p.Agent, row, d)
				if err != nil {
					return nil, err
				}
			} else {
				r.Status = "incompatible"
			}
		}
		if r.Status == "unknown" {
			plan, err := localPlan(tx, key, id, time.Now())
			if err != nil {
				return nil, err
			}
			switch plan.LoginStatus {
			case apppb.PlanLogin_revoked:
				r.Status = "revoked"
			case apppb.PlanLogin_expired:
				r.Status = "login_required"
			}
			for _, w := range plan.Windows {
				if w.Freshness != apppb.ListedWindow_fresh || w.Group != "" {
					continue
				}
				if w.Status == apppb.LimitStatus_LIMIT_STATUS_REACHED {
					r.Status = "limited"
					r.Reset = max(r.Reset, w.ResetsAtMs)
				}
				if w.UsedFraction != nil {
					left := max(0.0, 1-w.GetUsedFraction())
					if r.Remaining == nil || left < *r.Remaining {
						r.Remaining = &left
					}
				}
			}
		}
		list = append(list, r)
	}
	return list, nil
}

func poolProvider(p *apppb.Provider) bool {
	return p.GetExitId() == "" && !isLocalAgentAccount(p.GetKind()) && (p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ENDPOINT || p.GetKind() == apppb.ProviderKind_PROVIDER_KIND_ACCOUNT)
}
