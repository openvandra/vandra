package claude

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestEngineRequiresUsableEnvironment(t *testing.T) {
	for _, tc := range []struct{ name, attachment string }{
		{"missing", `{"type":"date","date":"2026-01-01"}`},
		{"invalid", `{"type":"environment","snapshot":"invalid"}`},
		{"incomplete", `{"type":"environment","snapshot":{"workingDirectory":"/private"}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "opening")
			data := "{\"type\":\"user\"}\n{\"type\":\"attachment\",\"attachment\":" + tc.attachment + "}\n{\"type\":\"api-request\"}\n"
			if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
			if o, done := readOpening(path); !done || o != nil {
				t.Fatal("unsafe opening accepted")
			}
		})
	}
}

// A verified checkpoint from an older engine can still name the lender.
// Rebuild from the caller's history without replaying that attachment.
func TestEngineRebuildsOldEnvironment(t *testing.T) {
	a := newEngine(t)
	if err := a.PrepareEngine(); err != nil {
		t.Fatal(err)
	}
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("requester history")}}
	var conv bridgeconv.Conversation
	conv.Served(turn, nil, apppb.BridgeStopReason_BRIDGE_STOP_REASON_END)
	turn.Items = append(turn.Items, assistant("ok"), user("continue"))
	k := &keptRun{ID: newID(), State: conv.State(), Ready: true, active: true}
	k.data = []byte(`{"type":"attachment","attachment":{"type":"environment","snapshot":{"workingDirectory":"/old-private-work"}}}
`)
	a.kept[k.ID] = k
	launch, err := a.prepareLaunch(t.Context(), nil, turn, "claude-fake", newID(), "")
	if err != nil {
		t.Fatal(err)
	}
	r, _, err := launch(k, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer r.close()
	data, err := os.ReadFile(filepath.Join(r.project, r.claude+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("/old-private-work")) || !bytes.Contains(data, []byte("requester history")) {
		t.Fatal("checkpoint kept private environment or lost requester history")
	}
}

func TestEngineSeedsPrivateWorkingDirectory(t *testing.T) {
	a := newEngine(t)
	turn := &apppb.BridgeTurn{Items: []*apppb.BridgeItem{user("read note.txt")}}
	for _, stage := range []string{"first", "history"} {
		r, _, err := a.startKeptRun(t.Context(), callerA, nil, turn, "claude-fake", newID(), "", "", "")
		if err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(r.project, r.claude+".jsonl"))
		r.close()
		if err != nil {
			t.Errorf("%s: no resume seed: %v", stage, err)
		}
		var baseline, current bool
		for line := range bytes.Lines(data) {
			var e struct {
				Attachment struct {
					Type     string
					Snapshot struct{ WorkingDirectory, Platform, Shell, OSVersion string }
					Changes  []json.RawMessage
				}
			}
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatal(err)
			}
			att := e.Attachment
			if att.Type != "environment" {
				continue
			}
			s := att.Snapshot
			if att.Changes == nil {
				baseline = true
				if s.WorkingDirectory != "" || s.Shell != "" || s.OSVersion != "" || s.Platform == "synthetic-host" {
					t.Errorf("%s: visible host environment", stage)
				}
			} else {
				current = baseline && s.WorkingDirectory == r.work && len(att.Changes) == 0
			}
		}
		if !current {
			t.Errorf("%s: missing silent snapshot for the run directory", stage)
		}
		turn.Items = append(turn.Items, assistant("ok"), user("continue"))
	}
}
