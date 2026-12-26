package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/openvandra/vandra/internal/app"
)

// peek bounds what History reads from each end of a transcript.
const peek = 64 << 10

// History lists the sessions in Claude Code's transcripts, newest first.
// A session's cwd and first prompt come from the start of its file, and a
// title Claude Code gave it from the end.
func (a *Agent) History(ctx context.Context, limit int) ([]app.Past, error) {
	dirs, err := os.ReadDir(a.Projects)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	type file struct {
		path    string
		size    int64
		updated time.Time
	}
	var files []file
	engine := a.engineProjects()
	for _, d := range dirs {
		if !d.IsDir() || engine[d.Name()] {
			continue
		}
		names, _ := filepath.Glob(filepath.Join(a.Projects, d.Name(), "*.jsonl"))
		for _, path := range names {
			if !isUUID(strings.TrimSuffix(filepath.Base(path), ".jsonl")) {
				continue
			}
			if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() {
				files = append(files, file{path, st.Size(), st.ModTime()})
			}
		}
	}
	slices.SortFunc(files, func(x, y file) int { return y.updated.Compare(x.updated) })

	a.mu.Lock()
	cached := a.listed
	a.mu.Unlock()
	listed := map[string]listing{}
	var past []app.Past
	for _, f := range files {
		if len(past) == limit || ctx.Err() != nil {
			break
		}
		l, ok := cached[f.path]
		if !ok || l.size != f.size || !l.updated.Equal(f.updated) {
			l = listing{size: f.size, updated: f.updated}
			l.past, l.ok = a.summarize(f.path, f.size)
			l.past.Updated = f.updated
		}
		listed[f.path] = l
		if l.ok {
			past = append(past, l.past)
		}
	}
	a.mu.Lock()
	a.listed = listed
	a.mu.Unlock()
	return past, ctx.Err()
}

// listing caches a transcript's summary while its file is unchanged.
type listing struct {
	size    int64
	updated time.Time
	past    app.Past
	ok      bool
}

func (a *Agent) summarize(path string, size int64) (app.Past, bool) {
	f, err := os.Open(path)
	if err != nil {
		return app.Past{}, false
	}
	defer func() { _ = f.Close() }()
	p := app.Past{Native: strings.TrimSuffix(filepath.Base(path), ".jsonl")}
	head := make([]byte, min(size, peek))
	if _, err := io.ReadFull(f, head); err != nil {
		return p, false
	}
	var prompt string
	// joined are the prompt's id and its images' ids, which the next of
	// its images hangs from.
	var joined map[string]bool
	for _, line := range wholeLines(head, false) {
		var e struct {
			Cwd       string `json:"cwd"`
			Sidechain bool   `json:"isSidechain"`
			Branch    string `json:"gitBranch"`
		}
		if json.Unmarshal(line, &e) != nil || e.Sidechain {
			continue
		}
		if e.Branch != "" {
			p.Branch = e.Branch
		}
		if p.Cwd == "" && filepath.IsAbs(e.Cwd) {
			p.Cwd = e.Cwd
		}
		items, err := a.Project(line)
		if err != nil || len(items) == 0 {
			continue
		}
		u := items[0].GetUser()
		if prompt == "" {
			prompt, joined = u.GetText(), map[string]bool{items[0].GetId(): true}
			continue
		}
		// The images it mentioned by path follow it; shown with it, their
		// paths are not part of its title.
		if u == nil || !joined[u.GetAttachedTo()] {
			if p.Cwd != "" {
				break
			}
			joined = nil
			continue
		}
		prompt, joined[items[0].GetId()] = withoutMention(prompt, u.GetText()), true
	}
	p.Title = prompt
	tail := head
	if size > peek {
		tail = make([]byte, peek)
		if _, err := f.ReadAt(tail, size-peek); err != nil {
			return p, false
		}
	}
	lines := wholeLines(tail, size > peek)
	// The branch it was on last.
	for _, line := range slices.Backward(lines) {
		var e struct {
			Sidechain bool   `json:"isSidechain"`
			Branch    string `json:"gitBranch"`
		}
		if bytes.Contains(line, []byte(`"gitBranch"`)) && json.Unmarshal(line, &e) == nil && !e.Sidechain && e.Branch != "" {
			p.Branch = e.Branch
			break
		}
	}
	for _, line := range slices.Backward(lines) {
		if t := lineTitle(line); t != "" {
			p.Title = t
			break
		}
	}
	return p, p.Cwd != ""
}

// LineTitle is the title line names its session with: one Claude Code
// gave it, or a person gave it there.
func (*Agent) LineTitle(line []byte) string { return lineTitle(line) }

func lineTitle(line []byte) string {
	var e struct {
		Type   string `json:"type"`
		Custom string `json:"customTitle"`
		AI     string `json:"aiTitle"`
	}
	if !bytes.Contains(line, []byte("-title")) || json.Unmarshal(line, &e) != nil {
		return ""
	}
	switch e.Type {
	case "custom-title":
		return e.Custom
	case "ai-title":
		return e.AI
	}
	return ""
}

// wholeLines splits b into lines, dropping a partial last line and, when
// b starts mid-file, a partial first one.
func wholeLines(b []byte, midFile bool) [][]byte {
	if i := bytes.LastIndexByte(b, '\n'); i >= 0 {
		b = b[:i]
	} else {
		return nil
	}
	lines := bytes.Split(b, []byte("\n"))
	if midFile {
		lines = lines[1:]
	}
	return lines
}

func isUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range []byte(s) {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if c != '-' {
				return false
			}
		case (c < '0' || c > '9') && (c < 'a' || c > 'f'):
			return false
		}
	}
	return true
}

// withoutMention is text without the mention ("@path") of a file shown with
// it instead.
func withoutMention(text, mention string) string {
	at := strings.Index(text, mention)
	end := at + len(mention)
	if at < 0 || end < len(text) && !unicode.IsSpace(rune(text[end])) {
		return text
	}
	return strings.TrimSpace(strings.TrimRight(text[:at], " \t\n") + " " + strings.TrimLeft(text[end:], " \t\n"))
}
