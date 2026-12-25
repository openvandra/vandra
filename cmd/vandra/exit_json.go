package main

import (
	"encoding/hex"
	"encoding/json"
	"io"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/exit"
)

type cacheJSON struct {
	Requests    uint64   `json:"requests,string"`
	Read        int64    `json:"cacheRead,string"`
	Write       int64    `json:"cacheWrite,string"`
	RewriteRate *float64 `json:"rewriteRate"`
	High        bool     `json:"high"`
}

func cacheReport(w *apppb.CacheWindow) cacheJSON {
	c := cacheJSON{Requests: w.GetRequests(), Read: w.GetCacheRead(), Write: w.GetCacheWrite()}
	if rate, judged := exit.RewriteRate(w); judged && c.Requests > 0 {
		c.RewriteRate = &rate
		c.High = rate > exit.HighRewriteRate
	}
	return c
}

type grantEntryJSON struct {
	Agent    string `json:"agent"`
	Provider string `json:"provider"`
}

// Report only the public fields. The control reply also carries the
// borrower's identity and can gain new fields independently of the CLI.
type grantJSON struct {
	ID               string           `json:"id"`
	Label            string           `json:"label"`
	Entries          []grantEntryJSON `json:"entries"`
	State            string           `json:"state"`
	ExpiresMs        *int64           `json:"expiresMs,string"`
	RedeemByMs       int64            `json:"redeemByMs,string"`
	Turns            uint64           `json:"turns,string"`
	InputTokens      int64            `json:"inputTokens,string"`
	OutputTokens     int64            `json:"outputTokens,string"`
	CacheWriteTokens int64            `json:"cacheWriteTokens,string"`
	CacheHour        cacheJSON        `json:"cacheHour"`
	CacheDay         cacheJSON        `json:"cacheDay"`
}

func writeExitGrantsJSON(out io.Writer, grants []*apppb.ExitGrant, now int64) error {
	rows := make([]grantJSON, 0, len(grants))
	for _, g := range grants {
		row := grantJSON{
			ID: hex.EncodeToString(g.Id), Label: g.Label, State: grantState(g, now),
			Entries:    make([]grantEntryJSON, 0, len(g.Entries)),
			RedeemByMs: g.RedeemByMs, Turns: g.Turns, InputTokens: g.InputTokens, OutputTokens: g.OutputTokens,
			CacheWriteTokens: g.CacheWriteTokens, CacheHour: cacheReport(g.CacheHour), CacheDay: cacheReport(g.CacheDay),
		}
		for _, entry := range g.Entries {
			row.Entries = append(row.Entries, grantEntryJSON{Agent: entry.GetAgent(), Provider: entry.GetProvider()})
		}
		if g.ExpiresMs != exit.NoExpiry {
			row.ExpiresMs = &g.ExpiresMs
		}
		rows = append(rows, row)
	}
	return json.NewEncoder(out).Encode(rows)
}

func writeExitStatusJSON(out io.Writer, rows []exitAgentStatus, grants []*apppb.ExitGrant) error {
	type engine struct {
		Agent    string `json:"agent"`
		State    string `json:"state"`
		Allowed  bool   `json:"allowed"`
		Own      bool   `json:"own"`
		NoModels bool   `json:"noModels"`
		// PlaintextFallback: borrowed turns may persist in plaintext.
		PlaintextFallback bool `json:"plaintextFallback"`
		StoragePending    bool `json:"storagePending"`
	}
	engines := make([]engine, 0, len(rows))
	portChanged := false
	for _, r := range rows {
		// exitReachStatus appends a port warning to the engine list.
		if r.Agent == "exit" {
			portChanged = true
			continue
		}
		// A signed-in state may contain the account label. Other errors
		// can include local paths.
		state := "unavailable"
		switch {
		case r.Own:
			state = "signed in"
		case r.State == "signed out" || r.State == "not installed" || r.State == "sign-in unknown":
			state = r.State
		}
		engines = append(engines, engine{r.Agent, state, r.Allowed, r.Own, r.NoModels, r.PlaintextFallback, r.StoragePending})
	}
	hour, day := grantCacheTotals(grants)
	return json.NewEncoder(out).Encode(struct {
		Engines     []engine  `json:"engines"`
		PortChanged bool      `json:"portChanged"`
		CacheHour   cacheJSON `json:"cacheHour"`
		CacheDay    cacheJSON `json:"cacheDay"`
	}{engines, portChanged, cacheReport(hour), cacheReport(day)})
}
