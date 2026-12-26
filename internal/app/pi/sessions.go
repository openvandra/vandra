package pi

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const (
	// maxPaths bounds the session file cache.
	maxPaths = 1024
	// maxHead bounds what of a session file History reads for its title.
	maxHead = 256 << 10
	// maxLine bounds a session file's line read here.
	maxLine = 64 << 20
)

// Transcript is s's session file. pi copies what a fork keeps into the
// fork's own file.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	return app.Transcript{Path: a.TranscriptPath(s)}
}

// TranscriptPath finds the file of session native: pi names it after the
// time it began and the session's id.
func (a *Agent) TranscriptPath(s app.SessionRef) string {
	if p := a.path(s.Native); p != "" {
		return p
	}
	return filepath.Join(a.Sessions, "none")
}

func (a *Agent) path(native string) string {
	if !validID(native) {
		return ""
	}
	a.mu.Lock()
	p := a.paths[native]
	a.mu.Unlock()
	if p != "" {
		return p
	}
	var matches []string
	for _, f := range a.files() {
		if strings.HasSuffix(f.path, "_"+native+".jsonl") {
			matches = append(matches, f.path)
		}
	}
	if len(matches) != 1 {
		return ""
	}
	a.remember(native, matches[0])
	return matches[0]
}

func (a *Agent) remember(native, path string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.paths == nil || len(a.paths) >= maxPaths {
		a.paths = map[string]string{}
	}
	a.paths[native] = path
}

// validID reports whether id can be a session's: pi takes letters,
// digits, '.', '_' and '-', starting and ending with a letter or digit.
func validID(id string) bool {
	if id == "" || len(id) > 128 {
		return false
	}
	for i, r := range id {
		alnum := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !alnum && ((r != '.' && r != '_' && r != '-') || i == 0 || i == len(id)-1) {
			return false
		}
	}
	return true
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// sessionArgs are the arguments that open s's session: its own, a copy
// of its original, or a new one. A copy kept only through an earlier
// point is made once pi runs, by forking at the entry returned.
func (a *Agent) sessionArgs(s app.SessionRef) (args []string, forkAt string, err error) {
	switch {
	case s.Native != "":
		p := a.path(s.Native)
		if p == "" {
			return nil, "", fmt.Errorf("pi's session %s is gone", s.Native)
		}
		return []string{"--session", p}, "", nil
	case s.ForkFrom != "":
		from := a.path(s.ForkFrom)
		if from == "" {
			return nil, "", fmt.Errorf("pi's session %s is gone", s.ForkFrom)
		}
		if s.ForkAt != "" {
			at, err := nextPrompt(from, s.ForkAt)
			if err != nil {
				return nil, "", err
			}
			if at != "" {
				return []string{"--session", from}, at, nil
			}
		}
		return []string{"--fork", from, "--session-id", newID()}, "", nil
	}
	return []string{"--session-id", newID()}, "", nil
}

// nextPrompt finds the entry of the user's prompt that follows item in
// the session file at path, where pi forks to keep all before it; empty
// if item is the last one prompted for.
func nextPrompt(path, item string) (string, error) {
	at, ok := assistantAt(item)
	if !ok {
		return "", fmt.Errorf("pi: cannot fork at %s", item)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, maxLine)
	found := false
	for sc.Scan() {
		var e entry
		if json.Unmarshal(sc.Bytes(), &e) != nil || e.Type != "message" || e.Message == nil {
			continue
		}
		switch {
		case !found && e.Message.Role == "assistant" && e.Message.Timestamp == at:
			found = true
		case found && e.Message.Role == "user":
			return e.ID, nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	if !found {
		return "", fmt.Errorf("pi: no message %s to fork at", item)
	}
	return "", nil
}

// History lists the newest sessions in pi's session folders.
func (a *Agent) History(ctx context.Context, limit int) ([]app.Past, error) {
	files := a.files()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortFunc(files, func(x, y sessionFile) int { return y.mod.Compare(x.mod) })
	var past []app.Past
	for _, f := range files {
		if len(past) >= limit {
			break
		}
		if p, ok := head(f.path); ok {
			p.Updated = f.mod
			past = append(past, p)
		}
	}
	return past, nil
}

type sessionFile struct {
	path string
	mod  time.Time
}

// maxFiles bounds the session files looked through.
const maxFiles = 1 << 16

// files lists pi's session files: in a folder for each working directory,
// or, where pi was told a folder of its own, in that folder.
func (a *Agent) files() []sessionFile {
	var files []sessionFile
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			path := filepath.Join(dir, e.Name())
			switch {
			case len(files) >= maxFiles:
				return
			case e.IsDir() && depth == 0:
				walk(path, 1)
			case e.Type().IsRegular() && strings.HasSuffix(e.Name(), ".jsonl"):
				if info, err := e.Info(); err == nil {
					files = append(files, sessionFile{path, info.ModTime()})
				}
			}
		}
	}
	walk(a.Sessions, 0)
	return files
}

// head reads a session file's header and the start of its conversation,
// for its id, folder and title: the name it was given, else its first
// prompt.
func head(path string) (app.Past, bool) {
	f, err := os.Open(path)
	if err != nil {
		return app.Past{}, false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(io.LimitReader(f, maxHead))
	sc.Buffer(nil, maxHead)
	var p app.Past
	var prompt string
	for first := true; sc.Scan(); first = false {
		var e entry
		if json.Unmarshal(sc.Bytes(), &e) != nil {
			continue
		}
		switch {
		case first:
			if e.Type != "session" || !validID(e.ID) {
				return app.Past{}, false
			}
			var h struct {
				ID string `json:"id"`
			}
			_ = json.Unmarshal(sc.Bytes(), &h)
			p.Native, p.Cwd = h.ID, e.Cwd
		case e.Type == "session_info" && e.Name != "":
			p.Title = e.Name
		case prompt == "" && e.Type == "message" && e.Message != nil && e.Message.Role == "user":
			prompt, _ = textOf(blocks(e.Message.Content))
		}
	}
	if p.Native == "" {
		return app.Past{}, false
	}
	if p.Title == "" {
		p.Title = truncate(strings.Join(strings.Fields(prompt), " "), maxTitle)
	}
	return p, true
}
