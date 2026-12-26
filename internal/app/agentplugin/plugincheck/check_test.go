package plugincheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
	"github.com/openvandra/vandra/internal/apppb"
)

// asPlugin, as the first argument, has the test binary run as a plugin with
// the fault that follows.
const asPlugin = "plugincheck-test-fault"

func TestMain(m *testing.M) {
	if len(os.Args) == 3 && os.Args[1] == asPlugin {
		in, out := misheard(os.Args[2], os.Stdin, os.Stdout)
		err := agentplugin.Serve(func(_ context.Context, in agentplugin.Init) (app.Agent, error) {
			return &faulty{path: filepath.Join(in.Dir, "t.jsonl"), fault: os.Args[2]}, nil
		}, in, out)
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	cancelWait = time.Second
	os.Exit(m.Run())
}

// faulty keeps one session, and goes wrong as fault says.
type faulty struct {
	path, fault string
	reads       atomic.Int64
}

type line struct{ ID, Role, Text string }

func (f *faulty) add(role, text string) error {
	file, err := os.OpenFile(f.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	b, _ := json.Marshal(line{strconv.FormatInt(time.Now().UnixNano(), 36) + role, role, text})
	_, err = file.Write(append(b, '\n'))
	return errors.Join(err, file.Close())
}

func (f *faulty) Turn(ctx context.Context, s app.SessionRef, prompt app.Prompt, out app.Output) error {
	if err := out.Bind("one"); err != nil {
		return err
	}
	if f.fault == "rewrites" {
		_ = os.Remove(f.path)
	}
	if err := f.add("user", prompt.Text); err != nil {
		return err
	}
	if err := out.Live(app.Live{Item: &apppb.Item{Id: "live", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "h"}}}}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		if f.fault == "says the user stopped it" {
			return app.ErrTurnStopped
		}
		return context.Cause(ctx)
	case <-time.After(200 * time.Millisecond):
	}
	if f.fault == "silent" {
		return nil
	}
	return f.add("agent", "hello")
}

func (f *faulty) Transcript(app.SessionRef) app.Transcript { return app.Transcript{Path: f.path} }

func (f *faulty) Project(b []byte) ([]*apppb.Item, error) {
	var l line
	if err := json.Unmarshal(b, &l); err != nil {
		return nil, err
	}
	it := &apppb.Item{Id: l.ID, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: l.Text}}}
	if l.Role == "agent" {
		it.Kind = &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: l.Text}}
	}
	if f.fault == "renames" {
		it.Id += strconv.FormatInt(f.reads.Add(1), 10)
	}
	return []*apppb.Item{it}, nil
}

func (f *faulty) History(context.Context, int) ([]app.Past, error) {
	return []app.Past{{Native: "one"}}, nil
}

func (f *faulty) Models(context.Context) ([]*apppb.Model, error) {
	return []*apppb.Model{{Id: "m"}}, nil
}

func (f *faulty) Commands(context.Context) ([]*apppb.Command, error) {
	return nil, nil
}

func (f *faulty) Account(context.Context) (*apppb.AgentAccount, *apppb.AgentRestrictions, error) {
	if f.fault == "is signed out" {
		return nil, nil, app.ErrSignedOut
	}
	return &apppb.AgentAccount{}, nil, nil
}

func (f *faulty) Permissions() []*apppb.PermissionLevel {
	return []*apppb.PermissionLevel{{Id: "default", Label: "Default"}}
}

func try(t *testing.T, argv ...string) (string, error) {
	t.Helper()
	var said bytes.Buffer
	timeout := 20 * time.Second
	if strings.HasSuffix(argv[len(argv)-1], " never answers") {
		timeout = 3 * time.Second
	}
	err := Run(t.Context(), Options{Argv: argv, Prompt: "hello there", Timeout: timeout}, &said)
	t.Log("\n" + said.String())
	return said.String(), err
}

// What breaks a session in a Node is what the check is for: each fault is
// found, at the step that says where to look.
func TestFaultsAreFound(t *testing.T) {
	for _, tc := range []struct{ fault, step string }{
		{"", ""},
		{"says the user stopped it", ""},
		{"is signed out", ""},
		{"renames", "read"},
		{"silent", "items"},
		{"rewrites", "next turn"},
		{"read ignores from", "read"},
		{"read ignores to", "read"},
		{"read ignores maxLines", "read"},
		{"stream ignores from", "stream"},
		{"stream ignores to", "stream"},
		{"stream never ends", "stream"},
		{"stream ignores its window", "stream"},
		{"models never answers", "models"},
		{"commands never answers", "commands"},
		{"account never answers", "account"},
		{"history never answers", "history"},
		{"turn then quits", "running"},
		{"turn then logs", "running"},
		{"history then quits", "running"},
		{"history then logs", "running"},
	} {
		t.Run("fault="+tc.fault, func(t *testing.T) {
			t.Parallel()
			said, err := try(t, os.Args[0], asPlugin, tc.fault)
			var failed []string
			for l := range strings.Lines(said) {
				if rest, ok := strings.CutPrefix(l, "FAIL  "); ok {
					failed = append(failed, strings.TrimSpace(rest[:12]))
				}
			}
			if tc.step == "" {
				if err != nil || len(failed) != 0 {
					t.Fatalf("a sound plugin did not pass: %v %v", err, failed)
				}
				return
			}
			if !errors.Is(err, ErrFailed) || len(failed) == 0 || failed[0] != tc.step {
				t.Fatalf("found %v (%v), not %q", failed, err, tc.step)
			}
		})
	}
}

// A Node's directories are absolute, and what a plugin answers with them is
// to be: one given relative is not to make a sound plugin fail.
func TestARelativeDirectoryIsMadeAbsolute(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Chdir(t.TempDir())
	if err := os.Mkdir("work", 0o700); err != nil {
		t.Fatal(err)
	}
	var said bytes.Buffer
	o := Options{Argv: []string{self, asPlugin, ""}, Dir: "files", Cwd: "work", Prompt: "hello there", Timeout: 20 * time.Second}
	if err := Run(t.Context(), o, &said); err != nil {
		t.Fatalf("%v\n%s", err, said.String())
	}
}

// A call the plugin never answers does not hold up an interrupted check.
func TestAnInterruptEndsTheCheck(t *testing.T) {
	ctx, interrupt := context.WithCancel(t.Context())
	defer interrupt()
	said := &waiting{until: "ok    stream", then: interrupt}
	ended := make(chan error, 1)
	go func() {
		o := Options{Argv: []string{os.Args[0], asPlugin, "next turn never answers"}, Prompt: "hello there", Timeout: time.Hour}
		ended <- Run(ctx, o, said)
	}()
	select {
	case err := <-ended:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the check goes on")
	}
}

// waiting calls then once until was written.
type waiting struct {
	until string
	then  func()
}

func (w *waiting) Write(b []byte) (int, error) {
	if strings.HasPrefix(string(b), w.until) {
		time.AfterFunc(100*time.Millisecond, w.then)
	}
	return len(b), nil
}

func TestARefusalLetsTheTurnGoOn(t *testing.T) {
	var ask apppb.Request
	ask.Kind = &apppb.Request_Permission{Permission: &apppb.Permission{Options: []*apppb.Option{
		{Id: "stop", Kind: apppb.OptionKind_OPTION_KIND_REJECT_AND_STOP},
		{Id: "refuse", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
	}}}
	if got, err := newOutput("").Ask(t.Context(), &ask); err != nil || got.Option != "refuse" {
		t.Fatal(got, err)
	}
}

// The example speaks the protocol by hand and is what authors start from:
// a change it does not survive is one their plugins do not either.
func TestTheExamplePasses(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "agent-plugin")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	if out, err := exec.Command("go", "build", "-o", bin, "../../../../examples/agent-plugin").CombinedOutput(); err != nil {
		t.Fatalf("building the example: %v\n%s", err, out)
	}
	said, err := try(t, bin)
	if err != nil {
		t.Fatal(err)
	}
	for l := range strings.Lines(said) {
		if strings.HasPrefix(l, "note") {
			t.Errorf("the example has authors copy what a Node only puts up with: %s", l)
		}
	}
}
