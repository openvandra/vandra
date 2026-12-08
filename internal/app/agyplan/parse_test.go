package agyplan

import (
	"errors"
	"testing"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

// usageJSON is "agy usage --json" as documented; values are synthetic.
const usageJSON = `{"conversation_id":"","status":"SUCCESS","response":"Usage\ttext","duration_seconds":0,"num_turns":0,
"usage":{"input_tokens":0,"output_tokens":0},
"command":{"name":"usage","data":{"description":"Plan usage","groups":[
 {"name":"Gemini Models","description":"Models within this group: a, b","buckets":[
  {"id":"gemini-weekly","name":"Weekly Limit Remaining","description":"d","window":"weekly","remaining_fraction":0.25,"reset_time":"2030-01-08T16:00:00Z"},
  {"id":"gemini-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1.5,"reset_time":"2030-01-02T15:00:00Z"},
  {"id":"gemini-daily","name":"Daily","window":"daily","remaining_fraction":0.5,"reset_time":"2030-01-02T00:00:00Z"}]},
 {"name":"Claude and GPT models","description":"d","buckets":[
  {"id":"3p-weekly","window":"weekly","remaining_fraction":-0.2,"reset_time":"1970-01-01T00:00:00Z"},
  {"id":"3p-5h","window":"5h","remaining_fraction":1,"reset_time":"1970-01-01T00:00:00Z"}]}]}}}`

func TestParseReadsEachGroupsWindows(t *testing.T) {
	got, err := parse([]byte(usageJSON))
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		id, group string
		kind      apppb.LimitKind
		used      float64
		reset     int64
		status    apppb.LimitStatus
	}
	week := time.Date(2030, 1, 8, 16, 0, 0, 0, time.UTC).UnixMilli()
	five := time.Date(2030, 1, 2, 15, 0, 0, 0, time.UTC).UnixMilli()
	want := []row{
		{"gemini-weekly", "Gemini Models", apppb.LimitKind_LIMIT_KIND_WEEK, .75, week, apppb.LimitStatus_LIMIT_STATUS_OK},
		// More than all remaining is none used.
		{"gemini-5h", "Gemini Models", apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, 0, five, apppb.LimitStatus_LIMIT_STATUS_OK},
		// Less than none remaining is all used; the epoch is not started.
		{"3p-weekly", "Claude and GPT models", apppb.LimitKind_LIMIT_KIND_WEEK, 1, 0, apppb.LimitStatus_LIMIT_STATUS_REACHED},
		{"3p-5h", "Claude and GPT models", apppb.LimitKind_LIMIT_KIND_FIVE_HOUR, 0, 0, apppb.LimitStatus_LIMIT_STATUS_OK},
	}
	if len(got) != len(want) {
		t.Fatalf("got %d windows, want %d (the daily one left out): %v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.GetId() != w.id || g.GetGroup() != w.group || g.GetKind() != w.kind || g.GetUsedFraction() != w.used ||
			g.GetResetsAtMs() != w.reset || g.GetStatus() != w.status {
			t.Errorf("window %d = %v, want %+v", i, g, w)
		}
	}
}

func TestParseRejectsWhatIsNotAgysUsage(t *testing.T) {
	for name, c := range map[string]struct {
		in   string
		want error
	}{
		"malformed":     {`{"status":"SUCCESS","command":`, errShape},
		"failed":        {`{"status":"ERROR","command":{"name":"usage","data":{"groups":[]}}}`, errStatus},
		"other command": {`{"status":"SUCCESS","command":{"name":"help","data":{"groups":[]}}}`, errShape},
		"no windows":    {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"id":"d","window":"daily","remaining_fraction":1,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`, errShape},
		"no remaining":  {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"id":"w","window":"weekly","reset_time":"2030-01-01T00:00:00Z"}]}]}}}`, errShape},
		"bad reset":     {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"G","buckets":[{"id":"w","window":"weekly","remaining_fraction":1,"reset_time":"soon"}]}]}}}`, errShape},
		"unnamed group": {`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"","buckets":[{"id":"w","window":"weekly","remaining_fraction":1,"reset_time":"2030-01-01T00:00:00Z"}]}]}}}`, errShape},
	} {
		if got, err := parse([]byte(c.in)); !errors.Is(err, c.want) || got != nil {
			t.Errorf("%s: got %v, %v; want %v", name, got, err, c.want)
		}
	}
}
