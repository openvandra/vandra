package fakeagent

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/openvandra/vandra/internal/app"
)

// History lists the transcripts in Dir, titled by their first prompt.
func (a Agent) History(_ context.Context, limit int) ([]app.Past, error) {
	files, err := filepath.Glob(filepath.Join(a.Dir, "*.jsonl"))
	if err != nil {
		return nil, err
	}
	var past []app.Past
	for _, f := range files {
		st, err := os.Stat(f)
		if err != nil {
			continue
		}
		first, ok := firstLine(f)
		if !ok || first.Role != "user" {
			continue
		}
		past = append(past, app.Past{
			Native:  strings.TrimSuffix(filepath.Base(f), ".jsonl"),
			Cwd:     first.Cwd,
			Title:   first.Text,
			Updated: st.ModTime(),
		})
	}
	slices.SortFunc(past, func(x, y app.Past) int { return y.Updated.Compare(x.Updated) })
	return past[:min(len(past), limit)], nil
}

func firstLine(path string) (line, bool) {
	f, err := os.Open(path)
	if err != nil {
		return line{}, false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	var l line
	ok := sc.Scan() && json.Unmarshal(sc.Bytes(), &l) == nil
	return l, ok
}
