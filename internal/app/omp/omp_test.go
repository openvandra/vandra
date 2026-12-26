package omp

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/acpagent"
	"github.com/openvandra/vandra/internal/app/internal/fakeacp"
	"github.com/openvandra/vandra/internal/apppb"
)

const fakeEnv = "VANDRA_FAKE_OMP"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "acp-mcp" {
		if err := acpagent.BridgeMCP(context.Background(), os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	if o := os.Getenv(fakeEnv); o != "" {
		var opts fakeacp.Options
		_ = json.Unmarshal([]byte(o), &opts)
		if fakeacp.Serve(os.Stdin, os.Stdout, opts) != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func ctx(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func startIn(t *testing.T, dir string, o fakeacp.Options) *Agent {
	t.Helper()
	b, _ := json.Marshal(o)
	a, err := New(ctx(t), Config{
		Path:    os.Args[0],
		Dir:     dir,
		Version: "1.2.3",
		Env:     append(os.Environ(), fakeEnv+"="+string(b)),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	return a
}

func TestTurnPersistsAndRestoresModelsAndEffort(t *testing.T) {
	dir := t.TempDir()
	opts := fakeacp.Options{
		Dir:    t.TempDir(),
		Modes:  []string{"default", "plan"},
		Models: []string{"claude-sonnet", "gpt-5"},
	}
	a := startIn(t, dir, opts)
	if perms := a.Permissions(); len(perms) != 1 || perms[0].GetId() != "default" || perms[0].GetRisk() != apppb.PermissionRisk_PERMISSION_RISK_FULL {
		t.Fatalf("permissions = %v", perms)
	}
	if err := a.Turn(ctx(t), app.SessionRef{ID: "s0", Cwd: t.TempDir(), Permission: "plan"}, app.Prompt{Text: "hi"}, &output{}); err == nil {
		t.Fatal("accepted unsupported plan level")
	}
	out := &output{}
	s := app.SessionRef{ID: "s1", Cwd: t.TempDir(), Permission: "default", Model: "gpt-5", Effort: "low"}
	if err := a.Turn(ctx(t), s, app.Prompt{Text: "hi"}, out); err != nil {
		t.Fatal(err)
	}
	if !out.applied || out.bound == "" {
		t.Fatalf("applied=%v bound=%q", out.applied, out.bound)
	}
	s.Native = out.bound
	if got := lastReply(t, a, s); got != "Heard: hi [default gpt-5]" {
		t.Fatalf("replied %q", got)
	}
	models, err := a.Models(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 3 || models[0].Id != "" || models[2].Id != "gpt-5" || len(models[2].Efforts) != 2 {
		t.Fatalf("models = %v", models)
	}

	// A new Agent instance restores models and efforts from omp.json
	// before any session is opened.
	a.Close()
	a2 := startIn(t, dir, fakeacp.Options{Dir: t.TempDir()})
	restored, err := a2.Models(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(restored) != 3 || restored[1].Id != "claude-sonnet" || restored[2].Id != "gpt-5" || len(restored[2].Efforts) != 2 {
		t.Fatalf("restored = %v", restored)
	}
}

type output struct {
	bound   string
	applied bool
}

func (o *output) Live(app.Live) error { return nil }
func (o *output) Ask(context.Context, *apppb.Request) (app.Answer, error) {
	return app.Answer{}, nil
}
func (o *output) Bind(native string) error        { o.bound = native; return nil }
func (o *output) Submitted()                      {}
func (o *output) Applied() error                  { o.applied = true; return nil }
func (o *output) Alive()                          {}
func (o *output) Moved(string) error              { return nil }
func (o *output) Commands([]*apppb.Command) error { return nil }
func (o *output) Account(*apppb.AgentAccount, *apppb.AgentRestrictions) error {
	return nil
}
func (o *output) Limits([]*apppb.LimitWindow) error                             { return nil }
func (o *output) Call(context.Context, string, json.RawMessage) (string, error) { return "", nil }

func lastReply(t *testing.T, a *Agent, s app.SessionRef) string {
	t.Helper()
	b, err := os.ReadFile(a.Transcript(s).Path)
	if err != nil {
		t.Fatal(err)
	}
	reply := ""
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		items, err := a.Project([]byte(l))
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range items {
			if m := it.GetAgent(); m != nil {
				reply = m.GetText()
			}
		}
	}
	return reply
}
