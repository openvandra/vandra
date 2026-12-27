package agyacp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestColdResumeDistinguishesDefaultEffortFromReset(t *testing.T) {
	for _, method := range []string{"resume", "load"} {
		for _, tc := range []struct {
			name   string
			models []string
		}{
			{"empty", nil},
			{"unnamed", []string{""}},
		} {
			t.Run(method+"/"+tc.name, func(t *testing.T) {
				dir := t.TempDir()
				o := fakeOptions(t, googleTier)
				o.NoResume = method == "load"
				first := startIn(t, dir, o, "")
				s := app.SessionRef{ID: "v1", Cwd: t.TempDir(), Model: "gemini-b"}
				out := &output{}
				if err := first.Turn(ctx(t), s, app.Prompt{Text: "one"}, out); err != nil {
					t.Fatal(err)
				}
				s.Native = out.bound
				first.Close()

				check := func(turns int, effort string) {
					t.Helper()
					b, err := os.ReadFile(filepath.Join(o.Dir, "sessions.json"))
					if err != nil {
						t.Fatal(err)
					}
					var state struct {
						Sessions map[string]struct {
							Model, Effort string
							Turns         [][2]string
						}
					}
					if err := json.Unmarshal(b, &state); err != nil {
						t.Fatal(err)
					}
					got := state.Sessions[s.Native]
					if got.Model != s.Model || got.Effort != effort || len(got.Turns) != turns {
						t.Fatalf("native state: %+v", got)
					}
				}
				check(1, "high")
				o.Models = tc.models
				o.FailModel = map[string]int{s.Model: 5}
				next := startIn(t, dir, o, "")
				for range 2 {
					if err := next.Turn(ctx(t), s, app.Prompt{Text: "continue"}, &output{}); err != nil {
						t.Fatalf("unchanged default: %v", err)
					}
				}
				check(3, "high")
				s.Effort = "low"
				if err := next.Turn(ctx(t), s, app.Prompt{Text: "explicit"}, &output{}); err != nil {
					t.Fatal(err)
				}
				check(4, "low")
				s.Effort = ""
				refuseReset := func(a *Agent) {
					t.Helper()
					out := &trackingOutput{}
					if err := a.Turn(ctx(t), s, app.Prompt{Text: "reset"}, out); err == nil || out.submitted.Load() {
						t.Fatalf("reset without confirmation: %v", err)
					}
					check(4, "low")
				}
				refuseReset(next)
				next.Close()
				cold := startIn(t, dir, o, "")
				refuseReset(cold)
				cold.Close()

				o.Models, o.FailModel = []string{"gemini-a", "gemini-b"}, nil
				warm := startIn(t, dir, o, "")
				if err := warm.Turn(ctx(t), s, app.Prompt{Text: "reset"}, &output{}); err != nil {
					t.Fatal(err)
				}
				check(5, "high")
			})
		}
	}
}
