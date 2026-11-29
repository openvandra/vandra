package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// jsonAgent's transcript lines are JSON objects of one item each, decoded
// whole as an agent's are. A line with "use" is a request's usage, metered
// as Claude Code's are: lines without it are passed by undecoded.
type jsonAgent struct{ listAgent }

type jsonLine struct {
	ID    string `json:"id"`
	Text  string `json:"text,omitempty"`
	Model string `json:"model,omitempty"`
	Use   int64  `json:"use,omitempty"`
}

func (jsonAgent) Project(line []byte) ([]*apppb.Item, error) {
	var v jsonLine
	if err := json.Unmarshal(line, &v); err != nil {
		return nil, err
	}
	if v.Use > 0 {
		return []*apppb.Item{{Id: "usage:" + v.ID, Kind: &apppb.Item_Usage{Usage: &apppb.Usage{Input: v.Use}}}}, nil
	}
	return []*apppb.Item{{Id: v.ID, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: v.Text}}}}, nil
}

func (jsonAgent) Ledger(context.Context) ([]LedgerFile, error) { return nil, nil }
func (jsonAgent) Meter() Meter                                 { return jsonMeter{} }

type jsonMeter struct{}

func (jsonMeter) State() []byte         { return nil }
func (jsonMeter) Resume(_ []byte) error { return nil }

func (jsonMeter) Line(line []byte) []Usage {
	if !bytes.Contains(line, []byte(`"use"`)) {
		return nil
	}
	var v jsonLine
	if json.Unmarshal(line, &v) != nil || v.Use == 0 {
		return nil
	}
	return []Usage{{ID: v.ID, Provider: "anthropic", Model: v.Model, Tokens: Tokens{Input: v.Use}}}
}

// benchLines is how many lines appendBench writes.
const benchLines = 2000

// appendBench appends to a's transcript lines from the n-th on, like a
// long session's: short lines, every tenth carrying a picture as large as
// a screenshot and every fourth a request's usage. It returns their size.
func appendBench(b *testing.B, a jsonAgent, from, n int) int64 {
	var file bytes.Buffer
	for i := from; i < from+n; i++ {
		v := jsonLine{ID: fmt.Sprintf("%036d", i), Text: strings.Repeat("x", 2<<10)}
		switch {
		case i%10 == 0:
			v.Text = strings.Repeat("x", 400<<10)
		case i%4 == 1:
			v.Text, v.Model, v.Use = "", "claude-sonnet-4-5", int64(i)
		}
		line, _ := json.Marshal(v)
		file.Write(line)
		file.WriteByte('\n')
	}
	f, err := os.OpenFile(a.Transcript(SessionRef{ID: sid}).Path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		b.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if _, err := f.Write(file.Bytes()); err != nil {
		b.Fatal(err)
	}
	return int64(file.Len())
}

// BenchmarkIndexTranscript measures indexing a long transcript whole, as
// when it is first opened, and each part of it: reading the file,
// projecting its lines and metering them; and reading its last page,
// priced.
func BenchmarkIndexTranscript(b *testing.B) {
	a := jsonAgent{listAgent{dir: b.TempDir()}}
	size := appendBench(b, a, 0, benchLines)
	path := a.Transcript(SessionRef{ID: sid}).Path
	readAll := func() [][]byte {
		lines, _, err := ReadRange(path, 0, size, benchLines, size)
		if err != nil {
			b.Fatal(err)
		}
		return lines
	}
	b.Run("whole", func(b *testing.B) {
		b.SetBytes(size)
		for b.Loop() {
			tr := newTranscripts(sessionsOf(a), embedded, newFollower())
			if err := tr.warm(b.Context(), sid); err != nil {
				b.Fatal(err)
			}
			if _, head := tr.head(sid); head != benchLines {
				b.Fatalf("%d items", head)
			}
		}
	})
	b.Run("read", func(b *testing.B) {
		b.SetBytes(size)
		for b.Loop() {
			readAll()
		}
	})
	lines := readAll()
	b.Run("project", func(b *testing.B) {
		b.SetBytes(size)
		for b.Loop() {
			projectLines(a, lines)
		}
	})
	b.Run("meter", func(b *testing.B) {
		b.SetBytes(size)
		for b.Loop() {
			meterLines(a.Meter(), lines)
		}
	})
	b.Run("last-page", func(b *testing.B) {
		tr := newTranscripts(sessionsOf(a), embedded, newFollower())
		if err := tr.warm(b.Context(), sid); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			page, err := tr.ReadLog(b.Context(), keywire.Peer{}, transcript(sid), benchLines-100, 100, 64<<20)
			if err != nil || len(page.Entries) != 100 {
				b.Fatal(len(page.Entries), err)
			}
		}
	})
}

// BenchmarkOpenTranscript measures opening a long transcript and reading
// its last page with a cache of its index: empty, as at the first open;
// filled, as after the Node restarts; and as it grows by a few lines
// between reads.
func BenchmarkOpenTranscript(b *testing.B) {
	a := jsonAgent{listAgent{dir: b.TempDir()}}
	size := appendBench(b, a, 0, benchLines)
	open := func(b *testing.B, cache TranscriptIndex) *transcripts {
		tr := newTranscripts(sessionsOf(a), embedded, newFollower())
		tr.cache = func() TranscriptIndex { return cache }
		page, err := tr.ReadLog(b.Context(), keywire.Peer{}, transcript(sid), benchLines-100, 100, 64<<20)
		if err != nil || len(page.Entries) != 100 {
			b.Fatal(len(page.Entries), err)
		}
		return tr
	}
	b.Run("cold", func(b *testing.B) {
		b.SetBytes(size)
		for b.Loop() {
			open(b, newMemTranscripts())
		}
	})
	cache := newMemTranscripts()
	open(b, cache)
	b.Run("restart", func(b *testing.B) {
		for b.Loop() {
			open(b, cache)
		}
	})
	b.Run("grow", func(b *testing.B) {
		tr := open(b, cache)
		path := a.Transcript(SessionRef{ID: sid}).Path
		_, at := tr.head(sid)
		head := int(at)
		for b.Loop() {
			b.StopTimer()
			var add bytes.Buffer
			for range 10 {
				line, _ := json.Marshal(jsonLine{ID: fmt.Sprintf("%036d", head), Model: "claude-sonnet-4-5", Use: int64(head)})
				add.Write(line)
				add.WriteByte('\n')
				head++
			}
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
			if err != nil {
				b.Fatal(err)
			}
			_, err = f.Write(add.Bytes())
			_ = f.Close()
			if err != nil {
				b.Fatal(err)
			}
			b.StartTimer()
			page, err := tr.ReadLog(b.Context(), keywire.Peer{}, transcript(sid), uint64(head-10), 100, 64<<20)
			if err != nil || len(page.Entries) != 10 {
				b.Fatal(len(page.Entries), err)
			}
		}
	})
}
