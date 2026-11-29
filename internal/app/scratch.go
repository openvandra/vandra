package app

import (
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// scratchAlphabet and scratchLen make a scratch directory's name: random,
// as nothing about a conversation names it well, and short to type.
const (
	scratchAlphabet = "abcdefghijkmnpqrstuvwxyz23456789"
	scratchLen      = 8
)

// maxScratchTries bounds the names tried for one session.
const maxScratchTries = 16

// scratchDir gives s, a session in no project, a directory of its own:
// under the day it began, a random name ("2026-11-16/k7m2xq9a"). The name
// stays: its agent keeps its history by it. It is made last, so only a
// create that fails to commit leaves one behind, empty.
func (a *App) scratchDir(tx state.Tx, s *apppb.Session) error {
	place, err := a.scratchRow(tx)
	if err != nil {
		return err
	}
	day := filepath.Join(place.GetPath(), time.UnixMilli(s.GetCreatedMs()).Format(time.DateOnly))
	unavailable := &state.Rejection{Code: "unavailable", Message: "cannot make the session's directory"}
	if err := os.MkdirAll(day, 0o700); err != nil {
		return unavailable
	}
	for range maxScratchTries {
		dir := filepath.Join(day, scratchName())
		err := os.Mkdir(dir, 0o700)
		if err == nil {
			s.Cwd = dir
			return nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return unavailable
		}
	}
	return unavailable
}

// scratchName is a random directory name from scratchAlphabet.
func scratchName() string {
	b := make([]byte, scratchLen)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = scratchAlphabet[int(b[i])%len(scratchAlphabet)]
	}
	return string(b)
}

// isScratch reports whether dir is one the Node made for a session: a
// name under a day under a scratch root, the one in use or an earlier one.
func (a *App) isScratch(tx state.Tx, dir string) (bool, error) {
	if a.Scratch == "" {
		return false, nil
	}
	place, err := a.scratchRow(tx)
	if err != nil {
		return false, err
	}
	for _, root := range append([]string{place.GetPath()}, place.GetEarlier()...) {
		rest, ok := strings.CutPrefix(dir, root+string(filepath.Separator))
		if !ok {
			continue
		}
		day, name, ok := strings.Cut(rest, string(filepath.Separator))
		if ok && day != "" && name != "" && !strings.ContainsRune(name, filepath.Separator) {
			return true, nil
		}
	}
	return false, nil
}

const (
	scratchCollection = "scratch"
	// maxEarlierScratch bounds the earlier roots kept.
	maxEarlierScratch = 16
)

// scratchRow is where sessions in no project are made: as a client chose,
// else the Node's default, the one before it kept as earlier.
func (a *App) scratchRow(tx state.Tx) (*apppb.Scratch, error) {
	row := &apppb.Scratch{Path: a.Scratch}
	b, ok, err := tx.Get(scratchCollection, scratchCollection)
	if err != nil || !ok {
		return row, err
	}
	if err := proto.Unmarshal(b, row); err != nil || row.GetChosen() || row.GetPath() == a.Scratch {
		return row, err
	}
	row.Earlier = moveEarlier(row.GetPath(), row.GetEarlier(), a.Scratch)
	row.Path = a.Scratch
	return row, nil
}

// moveEarlier is earlier once path is left for next: path first, next
// not among them, at most maxEarlierScratch.
func moveEarlier(path string, earlier []string, next string) []string {
	out := []string{path}
	for _, e := range earlier {
		if e != next && e != path {
			out = append(out, e)
		}
	}
	return out[:min(len(out), maxEarlierScratch)]
}

func putScratch(tx state.Tx, row *apppb.Scratch) error {
	b, err := proto.Marshal(row)
	if err != nil {
		return err
	}
	return tx.Put(scratchCollection, scratchCollection, b)
}

// publishScratch shows clients where sessions in no project are made.
func (a *App) publishScratch(ctx context.Context) error {
	if a.Scratch == "" {
		return nil
	}
	return a.srv.Update(ctx, func(tx state.Tx) error {
		row, err := a.scratchRow(tx)
		if err != nil {
			return err
		}
		return putScratch(tx, row)
	})
}

func (a *App) setScratch(tx state.Tx, m *apppb.SetScratch) error {
	if a.Scratch == "" {
		return invalid("this Node keeps no sessions outside projects")
	}
	if err := validDir(m.GetPath()); err != nil {
		return invalid("path must be an absolute, clean path to an existing directory")
	}
	path := realDir(m.GetPath())
	row, err := a.scratchRow(tx)
	if err != nil {
		return err
	}
	if path != row.GetPath() {
		row.Path, row.Earlier = path, moveEarlier(row.GetPath(), row.GetEarlier(), path)
	} else if row.GetChosen() {
		return nil
	}
	row.Chosen = true
	return putScratch(tx, row)
}
