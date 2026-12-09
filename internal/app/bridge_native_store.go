package app

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Bowl42/vandra/internal/apppb"
)

const nativeTTL = time.Hour + 5*time.Minute
const maxNativeBlob = 8 << 20
const maxNativeFiles = 128
const maxNativeTotal = 256 << 20

// A session's subagents and side requests each keep a checkpoint of their
// thread: at most maxSessionNative of them, of maxSessionNativeBytes, the
// least recently used going first.
const (
	maxSessionNative      = 32
	maxSessionNativeBytes = 64 << 20
)

type nativeRecord struct {
	// Session is the session's name, hashed; Conversation, its thread's.
	Session              string
	Conversation, Target string
	Used                 time.Time
	Native               *apppb.BridgeNative
}

type nativeStore struct{ root string }

func (s nativeStore) path(conversation, target string) string {
	return filepath.Join(s.root, conversation+"-"+target+".json")
}
func readNativeRecord(path string) *nativeRecord {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	b, err := io.ReadAll(io.LimitReader(f, 13<<20+1))
	var r nativeRecord
	if err != nil || len(b) > 13<<20 || json.Unmarshal(b, &r) != nil || r.Native == nil || len(r.Native.Data) > maxNativeBlob || len(r.Native.Binding) > 1<<20 || len(r.Native.Mac) != 32 {
		return nil
	}
	return &r
}

func (s nativeStore) get(conversation, target string) *apppb.BridgeNative {
	r := readNativeRecord(s.path(conversation, target))
	if r == nil || r.Conversation != conversation || r.Target != target || time.Since(r.Used) > nativeTTL {
		return nil
	}
	return r.Native
}

func (s nativeStore) save(r nativeRecord) error {
	if err := os.MkdirAll(s.root, 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	path := s.path(r.Conversation, r.Target)
	if err := os.WriteFile(path+".tmp", b, 0o600); err != nil {
		return err
	}
	if err := os.Rename(path+".tmp", path); err != nil {
		return err
	}
	s.sweep(time.Now())
	return nil
}

func (s nativeStore) sweep(now time.Time) {
	entries, _ := os.ReadDir(s.root)
	type entry struct {
		path string
		r    *nativeRecord
		size int64
	}
	var all []entry
	var total int64
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		path := filepath.Join(s.root, e.Name())
		r := readNativeRecord(path)
		if r == nil || now.Sub(r.Used) > nativeTTL || filepath.Base(s.path(r.Conversation, r.Target)) != e.Name() {
			_ = os.Remove(path)
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		all = append(all, entry{path, r, info.Size()})
		total += info.Size()
	}
	slices.SortFunc(all, func(a, b entry) int { return b.r.Used.Compare(a.r.Used) })
	conversations, sessions, sessionBytes := map[string]int{}, map[string]int{}, map[string]int64{}
	count := 0
	for _, e := range all {
		conversations[e.r.Conversation]++
		sessions[e.r.Session]++
		sessionBytes[e.r.Session] += e.size
		if conversations[e.r.Conversation] > 2 || sessions[e.r.Session] > maxSessionNative ||
			sessionBytes[e.r.Session] > maxSessionNativeBytes || count >= maxNativeFiles {
			_ = os.Remove(e.path)
			total -= e.size
			sessions[e.r.Session]--
			sessionBytes[e.r.Session] -= e.size
			continue
		}
		count++
	}
	for i := len(all) - 1; i >= 0 && total > maxNativeTotal; i-- {
		e := all[i]
		if _, err := os.Stat(e.path); err == nil {
			_ = os.Remove(e.path)
			total -= e.size
		}
	}
}
