package app

import (
	"slices"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
)

func (a *App) updateModel(tx state.Tx, s *apppb.Session, provider, model, effort *string) error {
	return a.updateModelWith(tx, s, provider, model, effort, false)
}

func (a *App) updateModelAllowAccountSwitch(tx state.Tx, s *apppb.Session, provider, model, effort *string) error {
	return a.updateModelWith(tx, s, provider, model, effort, true)
}

func (a *App) updateModelWith(tx state.Tx, s *apppb.Session, provider, model, effort *string, allowAccountSwitch bool) error {
	if provider != nil || model != nil {
		db, err := readPools(tx)
		if err != nil {
			return err
		}
		if _, bound := db.Sessions[s.GetId()]; bound {
			return invalid("unbind the provider pool before changing provider or model")
		}
	}
	id, name, level := s.GetProvider(), s.GetModel(), s.GetEffort()
	providerChanged := provider != nil && *provider != id
	if providerChanged && !allowAccountSwitch {
		if a.supportsAgentAccounts(s.GetAgent()) && (s.GetNative() != "" || s.GetTurns() > 0) {
			return invalid("cannot change account after a conversation has started")
		}
		if err := a.checkTerminalSwitchConflict(s.GetId(), id, *provider); err != nil {
			return err
		}
	}
	if provider != nil {
		id = *provider
	}
	modelChanged := model != nil && *model != name
	if model != nil {
		name = *model
	}
	if effort != nil {
		level = *effort
	}
	if err := mayRunOwn(tx, s.GetAgent(), id); err != nil {
		return err
	}
	if id != "" && id != s.GetProvider() {
		p, err := loadProvider(tx, id)
		if err != nil && !isNotFound(err) {
			return err
		}
		if p.GetExitId() != "" {
			return a.switchToExit(tx, s, p, model, effort)
		}
	}
	return a.chooseModelWith(tx, s, id, name, level, providerChanged && model == nil, (providerChanged || modelChanged) && effort == nil, effort != nil && *effort != "")
}

func (a *App) switchToExit(tx state.Tx, s *apppb.Session, p *apppb.Provider, model, effort *string) error {
	if a.exitOff.Load() {
		return exitUnavailable()
	}
	plan, err := a.exitPlan(tx, p, time.Now())
	if err != nil {
		return err
	}
	if plan == nil {
		return &state.Rejection{Code: "unavailable", Message: "the Exit grant is missing, expired or revoked"}
	}
	offered, known, err := exitOffered(tx, p)
	if err != nil {
		return err
	}
	if plan.Availability == apppb.ListedPlan_offline || !known || namedDefault(offered) == "" {
		a.askExitModels(p.ExitId)
		return &state.Rejection{Code: "unavailable", Message: "the Exit or its models are unavailable; try again shortly"}
	}
	// Keep compatible inherited choices. Explicit choices are validated by chooseModel.
	name := s.GetModel()
	if model != nil {
		name = *model
	} else if !slices.ContainsFunc(offered, func(m *apppb.Model) bool { return m.Id == name }) {
		name = ""
	}
	if name == "" {
		name = namedDefault(offered)
	}
	level := ""
	if effort != nil {
		level = *effort
	}
	for _, m := range offered {
		if m.Id != name {
			continue
		}
		if effort == nil && slices.ContainsFunc(m.Efforts, func(e *apppb.Effort) bool { return e.Id == s.GetEffort() }) {
			level = s.GetEffort()
		}
		for _, w := range plan.Windows {
			if exitQuotaReached(w, m) {
				return &state.Rejection{Code: "unavailable", Message: "the Exit quota for model " + name + " is exhausted"}
			}
		}
		break
	}
	return a.chooseModel(tx, s, p.Id, name, level)
}

// Opaque windows can belong to another model on the same account.
func exitQuotaReached(w *apppb.ListedWindow, m *apppb.Model) bool {
	if w.Freshness != apppb.ListedWindow_fresh || w.Status != apppb.LimitStatus_LIMIT_STATUS_REACHED && w.GetUsedFraction() < 1 {
		return false
	}
	model := strings.ToLower(m.GetResolved())
	if model == "" {
		model = strings.ToLower(m.Id)
	}
	switch w.GroupId {
	case "gemini":
		return strings.Contains(model, "gemini")
	case "3p":
		return strings.Contains(model, "claude") || strings.Contains(model, "gpt")
	case "":
		switch w.Id {
		case "five_hour", "seven_day", "codex:primary", "codex:secondary":
			return true
		case "seven_day_opus", "seven_day_sonnet":
			return strings.Contains(model, strings.TrimPrefix(w.Id, "seven_day_"))
		}
	}
	return false
}
