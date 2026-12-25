package main

import (
	"bufio"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
)

// transcripts are the agent's own records: a file for each session, a line
// of JSON for each thing said. The Node keeps no copy. It asks where the
// file is, watches it grow, and has the plugin say what its lines mean.
type transcripts struct{ dir string }

// entry is one line of a transcript.
type entry struct {
	ID   string `json:"id"`
	Role string `json:"role"` // user, agent or interruption
	Text string `json:"text,omitempty"`
	Cwd  string `json:"cwd,omitempty"` // on what the person said
	At   int64  `json:"at"`            // Unix milliseconds
}

func openTranscripts(dir string) (transcripts, error) {
	if dir == "" {
		return transcripts{}, errors.New("the Node gave no directory")
	}
	dir = filepath.Join(dir, "transcripts")
	return transcripts{dir}, os.MkdirAll(dir, 0o700)
}

func (t transcripts) path(native string) string {
	return filepath.Join(t.dir, filepath.Base(native)+".jsonl")
}

// append adds e as one write, so the Node never sees half of a line it
// takes for whole.
func (t transcripts) append(native string, e entry) error {
	e.At = time.Now().UnixMilli()
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(t.path(native), os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(b, '\n'))
	return errors.Join(err, f.Close())
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// span is a PluginRange: whole lines of a file, from one byte up to
// another, within bounds.
type span struct {
	Path     string `json:"path"`
	From     int64  `json:"from,string"`
	To       int64  `json:"to,string"`
	MaxLines int    `json:"maxLines"`
	MaxBytes int64  `json:"maxBytes,string"`
}

// lines reads the whole lines of s, each with its newline.
func (s span) lines() ([][]byte, error) {
	f, err := os.Open(s.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(io.NewSectionReader(f, s.From, max(s.To-s.From, 0)))
	var out [][]byte
	var size int64
	for len(out) < s.MaxLines && size < s.MaxBytes {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			break // a line not yet finished is left for the next read
		}
		if err != nil {
			return nil, err
		}
		out = append(out, line)
		size += int64(len(line))
	}
	return out, nil
}

// read answers what lines mean: those of a range of the file, or lines the
// Node gives.
func (p *plugin) read(params json.RawMessage) (any, error) {
	var in struct {
		Range *span `json:"range"`
		Lines *struct {
			Lines [][]byte `json:"lines"`
		} `json:"lines"`
		Project bool `json:"project"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	var lines [][]byte
	switch {
	case in.Range != nil:
		var err error
		if lines, err = in.Range.lines(); err != nil {
			return nil, err
		}
	case in.Lines != nil:
		for _, l := range in.Lines.Lines {
			lines = append(lines, append(l, '\n'))
		}
	}
	return map[string]any{"read": linesRead(lines, in.Project)}, nil
}

// roomWait bounds the wait for room for a chunk.
const roomWait = 30 * time.Second

// stream answers as read does, a chunk at a time, for a long transcript. A
// chunk is sent only once the Node has room for it.
func (p *plugin) stream(ctx context.Context, id int64, params json.RawMessage) error {
	var in struct {
		Range   span `json:"range"`
		Project bool `json:"project"`
		Window  int  `json:"window"`
	}
	if err := decode(params, &in); err != nil {
		return err
	}
	room, done := p.conn.room(id, in.Window)
	defer done()
	for {
		lines, err := in.Range.lines()
		if err != nil || len(lines) == 0 {
			return err
		}
		for _, l := range lines {
			in.Range.From += int64(len(l))
		}
		select {
		case <-ctx.Done():
			return context.Cause(ctx)
		case <-room:
		case <-time.After(roomWait):
			// The Node may give a stream up without managing to say so.
			return errors.New("the Node made no room for a chunk")
		}
		p.conn.notify("stream/chunk", map[string]any{
			"stream": strconv.FormatInt(id, 10), "read": linesRead(lines, in.Project),
		})
	}
}

// history lists the sessions in the agent's own records, newest first, for
// a person to go on with one.
func (p *plugin) history(params json.RawMessage) (any, error) {
	var in struct {
		Limit int `json:"limit"`
	}
	if err := decode(params, &in); err != nil {
		return nil, err
	}
	type past struct {
		Native  string `json:"native"`
		Cwd     string `json:"cwd"`
		Title   string `json:"title"`
		Updated int64  `json:"updatedMs,string"`
	}
	files, err := filepath.Glob(filepath.Join(p.transcripts.dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	sessions := []past{}
	for _, path := range files {
		st, err := os.Stat(path)
		if err != nil {
			continue
		}
		first, err := span{Path: path, To: st.Size(), MaxLines: 1, MaxBytes: 1}.lines()
		var e entry
		if err != nil || len(first) == 0 || json.Unmarshal(first[0], &e) != nil {
			continue
		}
		sessions = append(sessions, past{Native: strings.TrimSuffix(filepath.Base(path), ".jsonl"),
			Cwd: e.Cwd, Title: e.Text, Updated: st.ModTime().UnixMilli()})
	}
	slices.SortFunc(sessions, func(a, b past) int { return cmp.Compare(b.Updated, a.Updated) })
	return map[string]any{"sessions": sessions[:min(len(sessions), max(in.Limit, 0))]}, nil
}
