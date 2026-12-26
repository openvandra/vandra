package app

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

// ExitInfo is one of the Network's Exits as "vandra exits" lists it.
type ExitInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// State is "reachable", "unreachable", "unknown", "revoked" or "expired".
	State string `json:"state"`
	// Via is, while reachable, the relay the last connection went through.
	Via string `json:"via,omitempty"`
	// ExpiresMs is when the grant ends; the largest int64 when it does
	// not, zero when not known.
	ExpiresMs int64 `json:"expires_ms,omitempty"`
	// Entries are what it lends: an agent's own sign-in, or agent/provider.
	Entries []string `json:"entries"`
	Turns   uint64   `json:"turns,omitempty"`
}

// NewExit is what "exits add" takes: a lender's offer code and the exact
// local addresses, if any, it may be dialled at, as Settings takes them.
type NewExit struct {
	Code      string   `json:"code"`
	Addresses []string `json:"addresses,omitempty"`
}

// exitsControl answers "exits", "exits add <NewExit as JSON>" and "exits
// remove <id or unique prefix>".
func (a *App) exitsControl(ctx context.Context, request string) (string, error) {
	f := strings.Fields(request)
	switch {
	case len(f) == 1:
		rows, err := a.exitRows(ctx)
		list := make([]ExitInfo, 0, len(rows))
		for _, r := range rows {
			list = append(list, exitInfo(r.exit, r.status))
		}
		return asJSON(list, err)
	case len(f) >= 3 && f[1] == "add":
		var n NewExit
		// The request holds a secret; no error repeats it.
		if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(request), "exits add"))), &n) != nil {
			return "", errors.New("exits add takes an offer as JSON")
		}
		add, err := exit.DecodeOffer(n.Code)
		if err != nil {
			return "", err
		}
		e, err := a.addExit(ctx, add, n.Addresses)
		if err != nil {
			return "", err
		}
		return asJSON(exitInfo(e, &apppb.ExitStatus{Reachability: "reachable"}), nil)
	case len(f) == 3 && f[1] == "remove":
		rows, err := a.exitRows(ctx)
		if err != nil {
			return "", err
		}
		var found *apppb.Exit
		for _, r := range rows {
			if strings.HasPrefix(r.exit.Id, f[2]) {
				if found != nil {
					return "", errors.New("more than one Exit begins with " + f[2])
				}
				found = r.exit
			}
		}
		if found == nil {
			return "", errors.New("no Exit begins with " + f[2])
		}
		if err := a.removeExit(ctx, found.Id); err != nil {
			return "", err
		}
		return "removed " + found.Host.GetName() + " " + found.Id, nil
	}
	return "", errors.New("unknown request")
}

func exitInfo(e *apppb.Exit, s *apppb.ExitStatus) ExitInfo {
	info := ExitInfo{ID: e.Id, Name: e.Host.GetName(), State: s.Reachability, Via: RelayHost(s.Via), ExpiresMs: s.ExpiresMs, Turns: s.Turns, Entries: []string{}}
	for _, p := range e.Providers {
		entry := p.Agent
		if p.Provider != "" {
			entry += "/" + p.Provider
		}
		info.Entries = append(info.Entries, entry)
	}
	return info
}
