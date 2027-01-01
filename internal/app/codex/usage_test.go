package codex

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const thread = "01a1b5e8-30ae-7fe0-ac41-76725510b0c4"

func TestLedgerListsRollouts(t *testing.T) {
	home := t.TempDir()
	for _, p := range []string{
		"sessions/2026/11/07/rollout-2026-11-07T12-00-00-" + thread + ".jsonl",
		"archived_sessions/rollout-2026-10-01T12-00-00-01a1b5e8-0000-7000-8000-000000000001.jsonl",
		"sessions/2026/11/07/rollout-broken.jsonl",
		"sessions/2026/11/07/notes.txt",
	} {
		path := filepath.Join(home, p)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	files, err := (&Agent{Home: home}).Ledger(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.Native)
	}
	slices.Sort(got)
	if want := []string{"01a1b5e8-0000-7000-8000-000000000001", thread}; !slices.Equal(got, want) || !files[0].Main {
		t.Fatalf("got %q", got)
	}
}

// meterRollout is the shape of Codex's own rollout: the session, then per
// turn its context, and per request a record of it and a token count.
var meterRollout = []string{
	`{"timestamp":"2026-11-07T12:07:11.436Z","type":"session_meta","payload":{"id":"` + thread + `","cwd":"/w","model_provider":"openai"}}`,
	`{"timestamp":"2026-11-07T12:07:11.462Z","type":"turn_context","payload":{"turn_id":"t1","cwd":"/w","model":"gpt-x"}}`,
	`{"timestamp":"2026-11-07T12:07:11.470Z","type":"response_item","payload":{"type":"message","content":[{"type":"output_text","text":"token_count is a word"}]}}`,
	`{"timestamp":"2026-11-07T12:07:11.474Z","type":"token_usage_record","payload":{"turn_id":"t1","response_id":"resp_1","usage":` +
		`{"input_tokens":1000,"cached_input_tokens":600,"cache_write_input_tokens":100,"output_tokens":50,"reasoning_output_tokens":20,"total_tokens":1050}}}`,
	`{"timestamp":"2026-11-07T12:07:11.475Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":` +
		`{"input_tokens":1000,"cached_input_tokens":600,"output_tokens":50},"model_context_window":258400}}}`,
	`{"timestamp":"2026-11-07T12:08:00.000Z","type":"turn_context","payload":{"turn_id":"t2","cwd":"/w","model":"gpt-y"}}`,
	`{"timestamp":"2026-11-07T12:08:01.000Z","type":"token_usage_record","payload":{"turn_id":"t2","response_id":"resp_2","usage":` +
		`{"input_tokens":10,"cached_input_tokens":0,"output_tokens":1}}}`,
	`{"timestamp":"2026-11-07T12:08:01.001Z","type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":` +
		`{"input_tokens":10,"output_tokens":1},"model_context_window":258400}}}`,
	`{"timestamp":"2026-11-07T12:08:02.000Z","type":"event_msg","payload":{"type":"token_count","info":null}}`,
}

func meterAll(lines []string) []app.Usage {
	m := (&Agent{}).Meter()
	var out []app.Usage
	for _, l := range lines {
		out = append(out, m.Line([]byte(l))...)
	}
	return out
}

func TestMeterReadsEachRequestOnce(t *testing.T) {
	got := meterAll(meterRollout)
	at := func(s string) time.Time { v, _ := time.Parse(time.RFC3339, s); return v }
	want := []app.Usage{
		{ID: "resp_1", At: at("2026-11-07T12:07:11.474Z"), Provider: "openai", Model: "gpt-x", Cwd: "/w",
			Tokens: app.Tokens{Input: 300, CacheRead: 600, CacheWrite: 100, Output: 50}},
		{ID: "resp_2", At: at("2026-11-07T12:08:01Z"), Provider: "openai", Model: "gpt-y", Cwd: "/w",
			Tokens: app.Tokens{Input: 10, Output: 1}, Window: 258400},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestMeterReadsOlderRolloutsFromTokenCounts(t *testing.T) {
	var old []string
	for _, l := range meterRollout {
		if !strings.Contains(l, "token_usage_record") {
			old = append(old, l)
		}
	}
	got := meterAll(old)
	if len(got) != 2 || got[0].ID != "" || got[0].Tokens != (app.Tokens{Input: 400, CacheRead: 600, Output: 50}) || got[1].Model != "gpt-y" {
		t.Fatalf("got %+v", got)
	}
}

// A meter resumed from another's state, as after the Node restarts, reads
// the rest of a rollout as that one would have.
func TestAResumedMeterReadsOnAsBefore(t *testing.T) {
	for cut := range meterRollout {
		whole, first := (&Agent{}).Meter(), (&Agent{}).Meter()
		var want, got []app.Usage
		for _, l := range meterRollout {
			want = append(want, whole.Line([]byte(l))...)
		}
		for _, l := range meterRollout[:cut] {
			got = append(got, first.Line([]byte(l))...)
		}
		next := (&Agent{}).Meter()
		if err := next.Resume(first.State()); err != nil {
			t.Fatal(err)
		}
		for _, l := range meterRollout[cut:] {
			got = append(got, next.Line([]byte(l))...)
		}
		if !slices.Equal(got, want) {
			t.Fatalf("cut at %d: got %+v, want %+v", cut, got, want)
		}
	}
}

func TestMeterInvalidatesContextOnAutomaticCompaction(t *testing.T) {
	got := meterAll([]string{
		`{"timestamp":"2026-11-07T12:08:00Z","type":"compacted","payload":{"message":"summary"}}`,
		`{"timestamp":"2026-11-07T12:08:01Z","type":"event_msg","payload":{"type":"item_completed","item":{"type":"ContextCompaction","id":"c"}}}`,
	})
	if len(got) != 2 || !got[0].Compacted || !got[1].Compacted || !got[1].At.After(got[0].At) {
		t.Fatalf("boundaries: %v", got)
	}
}

func TestCompactionReadsFirstRequestWindow(t *testing.T) {
	m := app.CompactionMeter(&Agent{})
	var last app.Usage
	for _, l := range meterRollout {
		for _, u := range m.Line([]byte(l)) {
			last = u
		}
		if strings.Contains(l, "model_context_window") {
			break
		}
	}
	if last.Model != "gpt-x" || last.Window != 258400 || last.Tokens.Prompt()+last.Tokens.Output != 1050 {
		t.Fatalf("measurement %+v", last)
	}
}
