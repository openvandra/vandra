package claude

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// A borrower's seal key opens its snapshots and nothing keeps it: not the
// vault, the engine's folders, the log or the events returned.
func TestSealKeyNeverLeaves(t *testing.T) {
	key := []byte("VANDRA-SEALKEY-MARK-0123456789ab")
	forms := [][]byte{key, []byte(hex.EncodeToString(key)), []byte(base64.StdEncoding.EncodeToString(key)), []byte(base64.RawURLEncoding.EncodeToString(key))}
	holds := func(b []byte) bool {
		for _, f := range forms {
			if bytes.Contains(b, f) {
				return true
			}
		}
		return false
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })

	a := newEngine(t)
	a.Vault = t.TempDir()
	a.probed = &probeResult{account: &apppb.AgentAccount{Label: "Synthetic"}}
	turn := &apppb.BridgeTurn{SealKey: bytes.Clone(key), Conversation: "marked", Items: []*apppb.BridgeItem{user("sample")}}
	held := turn.SealKey
	sealed := false
	err := a.Serve(t.Context(), callerA, nil, turn, func(ev *apppb.BridgeEvent) error {
		b, err := proto.Marshal(ev)
		if err != nil || holds(b) {
			t.Fatal("an event carries the seal key")
		}
		if d := ev.GetNative(); d != nil && len(d.Mac) > 0 {
			sealed = true
		}
		return nil
	})
	if err != nil || !sealed {
		t.Fatalf("no checkpoint: %v", err)
	}
	a.Close()
	if !bytes.Equal(held, make([]byte, 32)) || holds(turn.SealKey) {
		t.Fatal("seal key kept in the request")
	}
	if seals, _ := filepath.Glob(filepath.Join(a.Vault, "sealed", "*", "*.seal")); len(seals) == 0 {
		t.Fatal("nothing sealed: the scan below would prove nothing")
	}
	for _, root := range []string{a.Vault, filepath.Dir(a.Engine), a.Projects} {
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			b, err := os.ReadFile(path)
			if err == nil && holds(b) {
				t.Errorf("%s holds the seal key", path)
			}
			return err
		})
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
	if holds(logs.Bytes()) {
		t.Fatal("the log holds the seal key")
	}
}
