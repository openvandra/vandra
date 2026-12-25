package main

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/apppb"
	"github.com/openvandra/vandra/internal/node"
)

func TestExitReportSelectsOneGrantByFullID(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	dir, done := socketDir(t), make(chan error, 1)
	go func() {
		defer close(done)
		done <- runSyntheticExit(ctx, dir, "Synthetic")
	}()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("synthetic Exit: %v", err)
		}
	}()
	waitFor(t, ctx, done, func() error { _, err := node.AskExit(dir, `{"Command":"grants"}`); return err })
	report := func(command string, args ...string) (string, error) {
		var out bytes.Buffer
		err := runExitReport(command, append([]string{"--dir", dir}, args...), &out)
		return out.String(), err
	}
	if out, err := report("grants", "--json"); err != nil || out != "[]\n" {
		t.Fatalf("empty: %q %v", out, err)
	}
	for _, label := range []string{"first", "second"} {
		if _, err := node.AskExit(dir, `{"Command":"offer","Label":"`+label+`","Entries":[{"agent":"synthetic"}],"NoExpiry":true}`); err != nil {
			t.Fatal(err)
		}
	}
	table, err := report("grants")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(table), "\n")
	if len(lines) != 3 || strings.Join(strings.Fields(lines[0]), " ") != "ID LABEL ENTRIES TURNS INPUT OUTPUT EXPIRES STATE" {
		t.Fatal(table)
	}
	fields := strings.Fields(lines[2])
	if len(fields) != 8 || strings.Join(fields[1:], " ") != "second synthetic 0 0 0 never offered" {
		t.Fatal(table)
	}
	id := fields[0]
	if out, err := report("grants", "--id", id); err != nil || strings.Join(strings.Fields(out), " ") != strings.Join(strings.Fields(lines[0]+" "+lines[2]), " ") {
		t.Fatalf("filtered table: %q %v", out, err)
	}
	if out, err := report("status", "--id", id); err == nil || out != "" {
		t.Fatalf("status accepted --id: %q %v", out, err)
	}
	out, err := report("grants", "--json", "--id", strings.ToUpper(id))
	var rows []map[string]any
	if err != nil || json.Unmarshal([]byte(out), &rows) != nil || len(rows) != 1 || rows[0]["id"] != id || rows[0]["label"] != "second" || rows[0]["expiresMs"] != nil {
		t.Fatalf("grant: %q %v", out, err)
	}
	for _, bad := range []string{"", id[:10], strings.Repeat("z", 32), strings.Repeat("0", 32)} {
		if out, err := report("grants", "--json", "--id", bad); err == nil || out != "" {
			t.Fatalf("id %q: %q %v", bad, out, err)
		}
	}
	if out, err := report("status"); err != nil || strings.Join(strings.Fields(out), " ") != "cache rewrite 1h no requests · 24h no requests" {
		t.Fatalf("status: %q %v", out, err)
	}
	if out, err := report("status", "--json"); err != nil || !json.Valid([]byte(out)) {
		t.Fatalf("status JSON: %q %v", out, err)
	}
}

func TestExitJSONPreservesUsageWithoutIdentities(t *testing.T) {
	grants := []*apppb.ExitGrant{
		{Caller: []byte("private"), ExpiresMs: 101, Turns: 1<<63 + 1, CacheWriteTokens: 1<<53 + 1,
			CacheHour: &apppb.CacheWindow{Requests: 1, CacheRead: 10}, CacheDay: &apppb.CacheWindow{Requests: 4, CacheRead: 80000, CacheWrite: 20000}},
		{ExpiresMs: 100, CacheDay: &apppb.CacheWindow{Requests: 1, CacheRead: 100000}},
		{ExpiresMs: 99, Revoked: true},
	}
	var out bytes.Buffer
	if err := writeExitGrantsJSON(&out, grants, 100); err != nil {
		t.Fatal(err)
	}
	var rows []map[string]any
	if err := json.Unmarshal(out.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0]["state"] != "active" || rows[1]["state"] != "expired" || rows[2]["state"] != "revoked" ||
		rows[0]["expiresMs"] != "101" || rows[0]["turns"] != "9223372036854775809" || rows[0]["cacheWriteTokens"] != "9007199254740993" || strings.Contains(out.String(), "caller") || strings.Contains(out.String(), "cHJpdmF0ZQ==") {
		t.Fatal(out.String())
	}
	hour := rows[0]["cacheHour"].(map[string]any)
	day := rows[0]["cacheDay"].(map[string]any)
	if hour["rewriteRate"] != nil || day["rewriteRate"] != 0.2 || day["high"] != true {
		t.Fatal(out.String())
	}
	out.Reset()
	if err := writeExitStatusJSON(&out, []exitAgentStatus{{Agent: "synthetic", Own: true, State: "private account"}}, grants); err != nil {
		t.Fatal(err)
	}
	var summary struct {
		CacheDay struct {
			Requests    string
			RewriteRate float64
			High        bool
		}
	}
	if err := json.Unmarshal(out.Bytes(), &summary); err != nil || summary.CacheDay.Requests != "5" || summary.CacheDay.RewriteRate != 0.1 || summary.CacheDay.High || strings.Contains(out.String(), "private") {
		t.Fatalf("summary: %s %v", out.String(), err)
	}
}
