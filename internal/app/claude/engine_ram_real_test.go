//go:build bridgereal

package claude

import (
	"bytes"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/fakemodel"
	"github.com/openvandra/vandra/internal/apppb"
)

func TestRealHostedEngineMarker(t *testing.T) {
	model := fakemodel.NewAnthropic(t, func(fakemodel.AnthropicRequest) fakemodel.AnthropicReply {
		return fakemodel.AnthropicReply{Blocks: []fakemodel.Block{fakemodel.Text("ok")}}
	})
	a := nativeRealEngine(t, model.URL())
	if _, err := exec.LookPath(a.Command); err != nil {
		t.Fatal("Claude CLI unavailable in test environment")
	}
	a.EngineOnly = true
	root, err := os.MkdirTemp(os.Getenv("VANDRA_TEST_ENGINE_PARENT"), "eng-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(root) }()
	a.Engine = filepath.Join(root, "engine")
	a.Holds = filepath.Join(root, "holds")
	home := os.Getenv("HOME")
	tmp, exit := filepath.Join(home, "tmp"), filepath.Join(home, "exit")
	for _, dir := range []string{tmp, exit} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TMPDIR", tmp)
	a.Vault = exit
	logPath := filepath.Join(exit, "exit.log")
	log, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = log.Close() }()
	old := slog.Default()
	defer slog.SetDefault(old)
	slog.SetDefault(slog.New(slog.NewTextHandler(log, nil)))
	turn := &apppb.BridgeTurn{Conversation: "scan", Model: "claude-fake", System: secretMarker, Items: []*apppb.BridgeItem{user(secretMarker)}}
	got := nativeServe(t, a, callerA, turn)
	if got.err != nil || got.text != "ok" || !bytes.Contains(got.native.GetData(), []byte(secretMarker)) || len(modelReads(t, model, secretMarker)) == 0 {
		t.Fatalf("missing real CLI round trip: %q %v", got.text, got.err)
	}
	a.Close()
	assertNoNativeFiles(t, a)
	next := &Agent{Command: a.Command, Projects: a.Projects, Engine: filepath.Join(root, "next"), Holds: a.Holds, Vault: exit, EngineOnly: true}
	setNativeAccount(next, "synthetic@example.invalid")
	defer next.Close()
	turn.Items = append(turn.Items, assistant("ok"), user("continue"))
	resumed := nativeServe(t, next, callerA, turn)
	if resumed.err != nil || resumed.text != "ok" || !bytes.HasPrefix(resumed.native.GetData(), got.native.Data) {
		t.Fatalf("checkpoint lost across RAM generations: %v", resumed.err)
	}
	reads := modelReads(t, model, secretMarker)
	if len(reads) < 2 {
		t.Fatal("missing continuation request")
	}
	t.Logf("same model prefix across working directories: %t", goesOn(reads[0], reads[len(reads)-1], len(reads[0].messages)))
	for _, req := range model.Requests() {
		if bytes.Contains(req.Body, []byte(root)) {
			t.Log("working directory present in model request")
			break
		}
	}
	next.Close()
	if info, err := log.Stat(); err != nil || info.Size() == 0 {
		t.Fatal("missing Exit log output")
	}
	// HOME includes .claude.json, CLAUDE_CONFIG_DIR (including debug),
	// the persistent Exit log and the isolated OS temporary directory.
	files := regularFiles(t, home)
	var debug, config int
	for _, path := range files {
		if filepath.Base(filepath.Dir(path)) == "debug" {
			debug++
		}
		if filepath.Base(path) == ".claude.json" {
			config++
		}
		b, err := os.ReadFile(path)
		if err != nil || bytes.Contains(b, []byte(secretMarker)) {
			t.Errorf("cannot verify marker absence in %s: %v", path, err)
		}
	}
	t.Logf("scanned %d persistent files including exit.log, debug=%d .claude.json=%d", len(files), debug, config)
}
