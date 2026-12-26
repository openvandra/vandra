package claude

import (
	"bytes"
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/bridgeconv"
	"github.com/openvandra/vandra/internal/apppb"
)

const maxNative = 8 << 20
const nativeChunk = 1 << 20

type nativeBinding struct {
	Ver                                                                        int
	ID, Group, GrantID, Account, Provider, Model, Settings, Work, Agent, KeyID string
	Stop                                                                       apppb.BridgeStopReason
	State                                                                      bridgeconv.State
	Digest                                                                     [32]byte
	Used                                                                       time.Time
}

func nativeProvider(p *app.Provider) string {
	sum := sha256.Sum256([]byte(providerKey(p)))
	return hex.EncodeToString(sum[:])
}

func (a *Agent) nativeIdentity() string {
	a.probeMu.Lock()
	defer a.probeMu.Unlock()
	if a.probed == nil || a.probed.signedOut || a.probed.account == nil {
		return ""
	}
	b, _ := json.Marshal(a.probed.account)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

type nativeAuthority struct {
	Key     []byte
	Account string
}

func (a *Agent) writeNativeKey(key []byte, account string) error {
	root, err := os.OpenRoot(cmp.Or(a.Vault, a.keptRoot))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	b, err := json.Marshal(nativeAuthority{Key: key, Account: account})
	if err != nil {
		return err
	}
	defer clear(b)
	const tmp = "native.key.tmp"
	if err := root.Remove(tmp); err != nil && !os.IsNotExist(err) {
		return err
	}
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return err
	}
	if err := root.Rename(tmp, "native.key"); err != nil {
		return err
	}
	// Bindings MACed with a key whose name is lost in a crash could not be
	// resumed; the rename is durable before the key is used.
	if runtime.GOOS != "windows" {
		d, err := root.Open(".")
		if err != nil {
			return err
		}
		if err = errors.Join(d.Sync(), d.Close()); err != nil {
			return err
		}
	}
	a.nativeKey, a.nativeAccount = key, account
	return nil
}

func (a *Agent) loadNativeKey() error {
	root, err := os.OpenRoot(cmp.Or(a.Vault, a.keptRoot))
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	if st, err := root.Lstat("native.key"); err == nil && st.Mode() != 0600 && a.Vault != "" {
		return errors.New("unsafe native key")
	}
	f, err := root.Open("native.key")
	var b []byte
	if err == nil {
		b, err = io.ReadAll(io.LimitReader(f, 4097))
		defer clear(b)
		_ = f.Close()
	}
	var record nativeAuthority
	if err == nil && len(b) <= 4096 && json.Unmarshal(b, &record) == nil && len(record.Key) == 32 {
		a.nativeKey, a.nativeAccount = record.Key, record.Account
		return nil
	}
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	return a.writeNativeKey(key, "")
}

// An observed sign-out or identity change invalidates all earlier seals,
// including blobs for an account later signed back in.
func (a *Agent) nativeAccountChanged(identity string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := a.loadKept(); err != nil {
		return err
	}
	if a.nativeAccount == identity {
		return nil
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return err
	}
	return a.writeNativeKey(key, identity)
}

func (a *Agent) nativeMAC(binding []byte) []byte {
	h := hmac.New(sha256.New, a.nativeKey)
	_, _ = h.Write(binding)
	return h.Sum(nil)
}

// openNative is the run blob checkpoints, or why it is refused: a
// content-free reason, "" for no checkpoint offered.
func (a *Agent) openNative(blob *apppb.BridgeNative, group, identity, settings, model, provider, grantID string) (*keptRun, string) {
	switch {
	case blob == nil:
		return nil, ""
	case identity == "":
		return nil, "signed_out"
	case len(blob.Data) > maxNative || blob.Size > maxNative || len(blob.Binding) > 1<<20:
		return nil, "size"
	case !hmac.Equal(a.nativeMAC(blob.Binding), blob.Mac):
		return nil, "mac"
	}
	var b nativeBinding
	sum := sha256.Sum256(a.nativeKey)
	reference := len(blob.Data) == 0 && blob.Size > 0
	switch {
	case json.Unmarshal(blob.Binding, &b) != nil || b.Agent != "claude" || !validKeptID(b.ID) || b.State.Digest == "":
		return nil, "binding"
	case b.Ver != 2:
		return nil, "version"
	case !checkpointStop(b.Stop, b.State.Pending):
		return nil, "stop"
	case b.GrantID != grantID:
		return nil, "grant"
	case b.Group != group:
		return nil, "group"
	case b.Account != identity:
		return nil, "account"
	case b.Settings != settings:
		return nil, "settings"
	case b.Model != model || b.Provider != provider:
		return nil, "model"
	case time.Since(b.Used) > keptTTL || b.Used.After(time.Now().Add(time.Minute)):
		return nil, "ttl"
	case b.KeyID != hex.EncodeToString(sum[:]):
		return nil, "key"
	case !reference && sha256.Sum256(blob.Data) != b.Digest:
		return nil, "digest"
	case b.Work != "kept/"+b.ID+"/work":
		return nil, "work"
	case a.engineSessions[b.ID] || a.kept[b.ID] != nil || a.keptRefs[b.ID] > 0:
		return nil, "live"
	}
	return &keptRun{digest: b.Digest, ID: b.ID, GrantID: b.GrantID, Group: b.Group, Settings: b.Settings, Account: b.Account, Provider: b.Provider, Model: b.Model, State: b.State, Used: b.Used, Ready: true}, "ok"
}

// checkpointStop tells whether a session stopped for stop, waiting on
// pending, may be resumed: one that ended its turn, or that waits on the
// calls of its last answer, whose results its resumption is given.
func checkpointStop(stop apppb.BridgeStopReason, pending []string) bool {
	return stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_END && len(pending) == 0 ||
		stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL && len(pending) != 0
}

// appendResults records, after data, a session's transcript ending on
// the calls pending, their answers, as the transcript written of a
// requester's history records results.
func appendResults(data []byte, session, work string, pending []string, answers map[string]bridgeconv.Answer) []byte {
	var parent string
	for line := range bytes.Lines(data) {
		var entry struct{ UUID string }
		if json.Unmarshal(line, &entry) == nil && entry.UUID != "" {
			parent = entry.UUID
		}
	}
	// Its ids, derived from the session and the lines before, differ from
	// those of results recorded at any other point of it.
	w := transcriptWriter{transcriptOf: transcriptOf{session: session, work: work}, parent: parent, n: bytes.Count(data, []byte("\n"))}
	content := make([]any, len(pending))
	for i, id := range pending {
		a := answers[id]
		content[i] = (&resultEntry{res: &apppb.BridgeToolResult{CallId: id, Text: a.Text, Images: a.Images, Error: a.Failed}}).block()
	}
	w.entry("user", map[string]any{}, userMessage{Role: "user", Content: content})
	return bytes.Join([][]byte{data, w.buf.Bytes()}, nil)
}

// recorded tells whether data, Claude Code's transcript, holds the answer
// r stopped on: its message, or its calls.
func (r *run) recorded(data []byte, pending []string) bool {
	if !bytes.HasSuffix(data, []byte("\n")) {
		return false
	}
	if len(pending) == 0 {
		return bytes.Contains(data, []byte(r.assistantUUID))
	}
	for _, id := range pending {
		if !bytes.Contains(data, []byte(`"id":"`+id+`"`)) {
			return false
		}
	}
	return true
}

func (a *Agent) exportNative(ctx context.Context, r *run, previous *apppb.BridgeNative, stop apppb.BridgeStopReason, send func(*apppb.BridgeEvent) error) error {
	if r.kept == nil {
		return nil
	}
	a.mu.Lock()
	k := r.kept
	state := r.conv.State()
	settings := r.settings
	k.State, k.Settings, k.Used = state, settings, time.Now()
	k.Ready = checkpointStop(stop, state.Pending)
	ready, account := k.Ready, k.Account
	a.mu.Unlock()
	if !ready || account == "" || len(state.Pending) == 0 && r.assistantUUID == "" {
		return nil
	}
	path := filepath.Join(r.project, r.claude+".jsonl")
	var data []byte
	var digest [32]byte
	deadline := time.Now().Add(time.Second)
	for {
		// Claude Code writes its transcript a moment after it says what
		// is in it, and opens it with its first lines.
		f, err := os.Open(path)
		if err == nil {
			data, err = io.ReadAll(io.LimitReader(f, maxNative+1))
			_ = f.Close()
			if err != nil || len(data) > maxNative {
				return nil
			}
		} else if !os.IsNotExist(err) {
			return nil
		}
		if err == nil && r.recorded(data, state.Pending) {
			digest = sha256.Sum256(data)
			a.mu.Lock()
			if len(r.points) == maxPoints {
				r.points = slices.Delete(r.points, 0, 1)
			}
			r.points = append(r.points, point{state: state, settings: settings, size: len(data), digest: digest})
			a.mu.Unlock()
			break
		}
		if time.Now().After(deadline) {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	a.mu.Lock()
	sum := sha256.Sum256(a.nativeKey)
	binding, err := json.Marshal(nativeBinding{Ver: 2, ID: k.ID, GrantID: k.GrantID, Group: k.Group, Account: k.Account, Provider: k.Provider, Model: k.Model, Settings: k.Settings, Work: "kept/" + k.ID + "/work", Agent: "claude", KeyID: hex.EncodeToString(sum[:]), Stop: stop, State: k.State, Digest: digest, Used: k.Used})
	mac := a.nativeMAC(binding)
	a.mu.Unlock()
	if err != nil || len(binding) > 1<<20 {
		return nil
	}
	offset := 0
	if k.origin == "legacy" {
		previous = nil
		k.origin = ""
	}
	if previous != nil && len(previous.Data) <= len(data) && bytes.Equal(previous.Data, data[:len(previous.Data)]) {
		offset = len(previous.Data)
	}
	if previous != nil && len(previous.Data) == 0 && len(previous.Binding) <= 1<<20 && len(previous.Mac) == 32 && previous.Size > 0 && previous.Size <= uint64(len(data)) {
		var b nativeBinding
		a.mu.Lock()
		authentic := hmac.Equal(a.nativeMAC(previous.Binding), previous.Mac)
		a.mu.Unlock()
		if authentic && json.Unmarshal(previous.Binding, &b) == nil && b.GrantID == k.GrantID && sha256.Sum256(data[:previous.Size]) == b.Digest {
			offset = int(previous.Size)
		}
	}
	// An empty final delta refreshes the authenticated binding too.
	for {
		end := min(len(data), offset+nativeChunk)
		delta := &apppb.BridgeNativeDelta{Offset: uint64(offset), Data: data[offset:end]}
		if end == len(data) {
			delta.Binding = binding
			delta.Mac = mac
		}
		if err := send(&apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Native{Native: delta}}); err != nil {
			return err
		}
		if end == len(data) {
			r.sealMu.Lock()
			a.sealNative(ctx, k, r.sealKey, data, binding)
			r.sealMu.Unlock()
			return nil
		}
		offset = end
	}
}
