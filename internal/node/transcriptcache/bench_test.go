package transcriptcache

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

var words = strings.Fields("the deploy cluster worker queue retry token model session agent file test build 部署 集群 服务 配置 测试")

// text is n bytes or so of synthetic words.
func text(r *rand.Rand, n int) string {
	var b strings.Builder
	for b.Len() < n {
		b.WriteString(words[r.IntN(len(words))])
		b.WriteByte(' ')
	}
	return b.String()
}

// fill indexes sessions of 100 messages of about 500 bytes.
func fill(b *testing.B, x *Cache, sessions int) int64 {
	r := rand.New(rand.NewPCG(1, 2))
	var n int64
	for s := range sessions {
		f := app.IndexedFile{Path: fmt.Sprintf("/%d.jsonl", s), Agent: "claude", Native: fmt.Sprint(s), Pos: 1}
		entries := make([]app.Said, 100)
		for i := range entries {
			entries[i] = app.Said{Item: fmt.Sprint(i), At: int64(s*100 + i), Text: text(r, 500)}
			n += int64(len(entries[i].Text))
		}
		if err := x.Add(f, entries); err != nil {
			b.Fatal(err)
		}
	}
	return n
}

// BenchmarkIndex indexes 2000 messages into a new index.
func BenchmarkIndex(b *testing.B) {
	var n int64
	for i := 0; b.Loop(); i++ {
		x, err := Open(fmt.Sprintf("%s/%d.db", b.TempDir(), i))
		if err != nil {
			b.Fatal(err)
		}
		n += fill(b, x, 20)
		_ = x.Close()
	}
	b.SetBytes(n / int64(b.N))
}

func BenchmarkSearch(b *testing.B) {
	x, err := Open(b.TempDir() + "/cache.db")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	fill(b, x, 400) // 40k messages, about 20 MB
	for _, q := range []string{"retry token", "集群", "nowhere at all"} {
		b.Run(q, func(b *testing.B) {
			for b.Loop() {
				if _, err := x.Search(context.Background(), q, 50, ""); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkTranscriptIndex measures keeping the index of a growing
// transcript, a few items at a time, and taking up that of a long one, as
// on opening it after a restart: its head, the mark before its last page
// and that page's usage.
func BenchmarkTranscriptIndex(b *testing.B) {
	x, err := Open(b.TempDir() + "/cache.db")
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	h := app.TranscriptHead{Epoch: make([]byte, 16), Begun: true, Meter: []byte(`{"model":"m"}`),
		Segments: []app.TranscriptSegment{{Size: 1 << 30, Probe: make([]byte, 16)}}}
	keep := func(items int) {
		var marks []app.TranscriptMark
		usage := map[int]app.Usage{}
		for i := h.Items; i < h.Items+items; i++ {
			if i%64 == 0 {
				marks = append(marks, app.TranscriptMark{Item: i, Line: int64(i) << 10})
			}
			if i%4 == 1 {
				usage[i] = app.Usage{Provider: "anthropic", Model: "claude-sonnet-4-5", Tokens: app.Tokens{Input: 3, CacheRead: 40000, Output: 300}}
			}
		}
		from := h.Items
		h.Items += items
		if err := x.Save("long", from, h, marks, usage); err != nil {
			b.Fatal(err)
		}
	}
	for range 100 {
		keep(1000)
	}
	b.Run("save", func(b *testing.B) {
		for b.Loop() {
			keep(10)
		}
	})
	b.Run("open", func(b *testing.B) {
		for b.Loop() {
			got, ok, err := x.Head("long")
			if err != nil || !ok {
				b.Fatal(ok, err)
			}
			if _, _, err := x.Mark("long", got.Items-100); err != nil {
				b.Fatal(err)
			}
			if _, err := x.Usage("long", got.Items-100, got.Items); err != nil {
				b.Fatal(err)
			}
		}
	})
}
