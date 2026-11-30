package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

const (
	// uploadPrefix starts the names of blobs clients write to send.
	uploadPrefix = "upload/"
	// maxUpload bounds one file sent with a message.
	maxUpload = 32 << 20
	// maxUploads bounds what the Node keeps of them; past it, the files
	// least recently written or sent go first.
	maxUploads = 1 << 30
	// maxAttachments bounds the files sent with one message.
	maxAttachments = 16
	maxFileName    = 255
)

// File is a file sent with a turn's prompt, kept on disk under its own name.
type File struct {
	Name      string
	MediaType string
	Size      int64
	// Path is absolute; the file is the user's to read.
	Path string
	// At is where it sits in the prompt's text, as a byte offset at the
	// start of a character; 0, before it. Set only for an Interleaving
	// agent.
	At int
}

// Prompt is what the user gave a turn.
type Prompt struct {
	Text  string
	Files []File
}

func (a *App) up() uploads { return uploads{a.Uploads, maxUploads, &a.copying} }

// MaxBlob and WriteBlob keep the files clients write to send.
func (a *App) MaxBlob(ctx context.Context, peer keywire.Peer, prefix string) (int64, error) {
	return a.up().MaxBlob(ctx, peer, prefix)
}

func (a *App) WriteBlob(ctx context.Context, peer keywire.Peer, prefix string, data []byte) (string, error) {
	return a.up().WriteBlob(ctx, peer, prefix, data)
}

// uploads keeps the files clients write: their bytes in <dir>/<sha256>,
// and each name they are sent under linked to them in <dir>/named/<sha256>/.
type uploads struct {
	dir   string
	limit int64
	// copying are the copies being made, shared by all of the store's.
	copying *copying
}

func (u uploads) MaxBlob(context.Context, keywire.Peer, string) (int64, error) {
	return int64(maxUpload), nil
}

func (u uploads) WriteBlob(_ context.Context, _ keywire.Peer, _ string, data []byte) (string, error) {
	if u.dir == "" {
		return "", &state.Rejection{Code: "unavailable", Message: "this Node keeps no files"}
	}
	sum := sha256.Sum256(data)
	id := hex.EncodeToString(sum[:])
	path := filepath.Join(u.dir, id)
	if err := os.MkdirAll(u.dir, 0o700); err != nil {
		return "", err
	}
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := writeFile(u.dir, path, data); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", err
	}
	u.touch(id)
	u.trim(id)
	return uploadPrefix + id, nil
}

// touch marks the file id as used now, so that it is the last to go.
func (u uploads) touch(id string) {
	now := time.Now()
	_ = os.Chtimes(filepath.Join(u.dir, id), now, now)
}

// trim lets go of the least recently used files past u.limit, but never
// keep.
func (u uploads) trim(keep string) {
	entries, err := os.ReadDir(u.dir)
	if err != nil {
		return
	}
	type kept struct {
		id   string
		size int64
		used time.Time
	}
	var files []kept
	var total int64
	for _, e := range entries {
		if !validUpload(e.Name()) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		files = append(files, kept{e.Name(), info.Size(), info.ModTime()})
		total += info.Size()
	}
	slices.SortFunc(files, func(a, b kept) int { return a.used.Compare(b.used) })
	for _, f := range files {
		if total <= u.limit-u.copying.held() {
			break
		}
		if f.id == keep {
			continue
		}
		_ = os.RemoveAll(filepath.Join(u.dir, "named", f.id))
		_ = os.Remove(u.hashesPath(f.id))
		if os.Remove(filepath.Join(u.dir, f.id)) == nil {
			total -= f.size
		}
	}
}

// attach checks the files sent with text and describes each as the Node
// finds it.
func (u uploads) attach(text string, in []*apppb.Attachment) ([]*apppb.Attachment, error) {
	if len(in) > maxAttachments {
		return nil, invalid("a message takes at most 16 files")
	}
	out := make([]*apppb.Attachment, 0, len(in))
	for _, at := range in {
		if !textAt(text, int(at.GetAt())) {
			return nil, invalid("a file sits within its message's text, at the start of a character")
		}
		id, ok := strings.CutPrefix(at.GetBlob(), uploadPrefix)
		if !ok || !validUpload(id) {
			return nil, invalid("no file " + at.GetBlob())
		}
		if !validFileName(at.GetName()) {
			return nil, invalid("a file's name is 1 to 255 bytes, without a directory")
		}
		f, err := os.Open(filepath.Join(u.dir, id))
		if errors.Is(err, os.ErrNotExist) {
			return nil, &state.Rejection{Code: "not_found", Message: "the Node no longer has " + at.GetName() + ": attach it again"}
		}
		if err != nil {
			return nil, err
		}
		head := make([]byte, 512)
		n, _ := f.Read(head)
		info, err := f.Stat()
		_ = f.Close()
		if err != nil {
			return nil, err
		}
		u.touch(id)
		out = append(out, &apppb.Attachment{Blob: at.GetBlob(), Name: at.GetName(), MediaType: http.DetectContentType(head[:n]), Size: uint64(info.Size()), At: at.GetAt()})
	}
	return out, nil
}

// textAt says at is a place in text: within it, at the start of a
// character.
func textAt(text string, at int) bool {
	return at >= 0 && at <= len(text) && (at == len(text) || utf8.RuneStart(text[at]))
}

// files lays out what a turn was sent with text, each under its own name.
// A file placed past text, edited in the queue since, sits at its end.
func (u uploads) files(text string, in []*apppb.Attachment) ([]File, error) {
	out := make([]File, 0, len(in))
	for _, at := range in {
		id := strings.TrimPrefix(at.GetBlob(), uploadPrefix)
		dir := filepath.Join(u.dir, "named", id)
		path := filepath.Join(dir, at.GetName())
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		if err := os.Link(filepath.Join(u.dir, id), path); err != nil && !errors.Is(err, os.ErrExist) {
			if errors.Is(err, os.ErrNotExist) {
				return nil, errors.New("the Node no longer has " + at.GetName() + ": attach it again")
			}
			return nil, err
		}
		place := min(int(at.GetAt()), len(text))
		for !textAt(text, place) {
			place--
		}
		out = append(out, File{Name: at.GetName(), MediaType: at.GetMediaType(), Size: int64(at.GetSize()), Path: path, At: place})
	}
	return out, nil
}

func validUpload(id string) bool {
	if len(id) != 64 {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil && strings.ToLower(id) == id
}

func validFileName(name string) bool {
	return name != "" && len(name) <= maxFileName && utf8.ValidString(name) && name != "." && name != ".." &&
		!strings.ContainsAny(name, "/\\") && !strings.ContainsFunc(name, unicode.IsControl)
}

// writeFile writes path whole, through a temporary file in dir.
func writeFile(dir, path string, data []byte) error {
	f, err := os.CreateTemp(dir, ".new-")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
	}
	return err
}

// Told is p's text with the files the agent is not given otherwise, those
// not given, named after it by path for the agent to read.
func (p Prompt) Told(given func(File) bool) string {
	var lines []string
	for _, f := range p.Files {
		if given == nil || !given(f) {
			lines = append(lines, attachedMark+f.Path+"]")
		}
	}
	if len(lines) == 0 {
		return p.Text
	}
	note := strings.Join(lines, "\n")
	if p.Text == "" {
		return note
	}
	return p.Text + "\n\n" + note
}

// Interleaving is an Agent that gives the model a prompt's files where
// they sit in its text, by File.At.
type Interleaving interface {
	Interleaves() bool
}

// placed are files as agent is given them: where they sit in the text if
// it is Interleaving, all before it otherwise.
func placed(agent Agent, files []File) []File {
	if i, ok := as[Interleaving](agent); ok && i.Interleaves() {
		return files
	}
	for n := range files {
		files[n].At = 0
	}
	return files
}

// Piece is a part of a prompt as an Interleaving agent gives it: text, or
// a file.
type Piece struct {
	Text string
	File *File
}

// Pieces is p's text with the files given, those given says, where they
// sit in it, and the others named after it as Told names them.
func (p Prompt) Pieces(given func(File) bool) []Piece {
	text := p.Told(given)
	var files []File
	for _, f := range p.Files {
		if given(f) {
			files = append(files, f)
		}
	}
	slices.SortStableFunc(files, func(a, b File) int { return a.At - b.At })
	var out []Piece
	pos := 0
	for i := range files {
		if at := min(files[i].At, len(p.Text)); at > pos {
			out = append(out, Piece{Text: text[pos:at]})
			pos = at
		}
		out = append(out, Piece{File: &files[i]})
	}
	if pos < len(text) {
		out = append(out, Piece{Text: text[pos:]})
	}
	return out
}

// attachedMark starts the line naming a file sent with a message.
const attachedMark = "[Attached: "
