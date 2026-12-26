package app

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// RunningAfterUpgrade is what the transcript at path shows running in the
// background, indexed again as over a cache of an earlier format that had
// read the whole of it and knew of no task.
func RunningAfterUpgrade(t *testing.T, agent Agent, path string) []*apppb.BackgroundTask {
	t.Helper()
	cache := newMemTranscripts()
	read := func() *index {
		x := newIndex(agent, Transcript{Path: path}, cache)
		x.mu.Lock()
		defer x.mu.Unlock()
		if err := x.refresh(context.Background()); err != nil {
			t.Fatal(err)
		}
		return x
	}
	before := read()
	head := cache.heads[before.key]
	head.Reindex, head.Items, head.Tasks = true, 0, nil
	cache.heads[before.key] = head
	after := read()
	if !slices.Equal(before.epoch, after.epoch) || before.items != after.items {
		t.Fatal("offsets changed")
	}
	return *after.background.Load()
}

// TranscriptDigest indexes the transcript at path for agent, as the Node
// does, and hashes what the index keeps and the items its lines project:
// what TranscriptFormat versions. What names the file is left out.
func TranscriptDigest(t *testing.T, agent Agent, path string) string {
	t.Helper()
	cache := newMemTranscripts()
	x := newIndex(agent, Transcript{Path: path}, cache)
	x.mu.Lock()
	err := x.refresh(context.Background())
	x.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	var h strings.Builder
	head := cache.heads[x.key]
	fmt.Fprintf(&h, "head %d %v %v %q %q %v %d %d %x %d\n", head.Items, head.Begun, head.Chained, head.Meter, head.Tasks, head.Tailed, head.Cut, head.Start, head.Prev, head.PrevStart)
	fmt.Fprintf(&h, "title %q\n", head.Title)
	for _, s := range head.Segments {
		fmt.Fprintf(&h, "segment %d %v\n", s.Size, s.Full)
	}
	for _, m := range cache.marks[x.key] {
		fmt.Fprintf(&h, "mark %+v\n", m)
	}
	usage := cache.usage[x.key]
	for _, item := range slices.Sorted(maps.Keys(usage)) {
		u := usage[item]
		var at int64
		if !u.At.IsZero() {
			at = u.At.UnixMilli()
		}
		fmt.Fprintf(&h, "usage %d %q %q %q %d %v %+v %d\n", item, u.Provider, u.Through, u.Model, at, u.Unpriced, u.Tokens, u.Window)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	for {
		line, _, err := readLine(r)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		for _, it := range shown(projectLines(agent, [][]byte{line})[0], nil) {
			b, err := proto.MarshalOptions{Deterministic: true}.Marshal(it)
			if err != nil {
				t.Fatal(err)
			}
			fmt.Fprintf(&h, "item %x\n", b)
		}
	}
	sum := sha256.Sum256([]byte(h.String()))
	return hex.EncodeToString(sum[:])
}
