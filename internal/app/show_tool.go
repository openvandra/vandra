package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	fileShowCommand = "file.show"
	// maxShowFiles bounds the files of one call, and maxShown those a
	// turn shows.
	maxShowFiles = 8
	maxShown     = 32
)

// showable are the media types shown in the conversation: pictures, and
// videos a browser plays. Any other file shows as one to download.
var showable = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"video/mp4": true, "video/webm": true,
}

// maxInline is the largest picture or video a client reads whole, to
// show in the conversation; a larger one it downloads, as any file.
const maxInline = 32 << 20

func (a *App) offerShow() {
	a.offer("file_show", a.showTool)
}

// shownFile is how the tool tells of a file it showed: the agent reads
// it, and a client finds the file by its blob.
type shownFile struct {
	Name      string `json:"name"`
	MediaType string `json:"type"`
	Size      int64  `json:"size"`
	Blob      string `json:"blob"`
	Width     int    `json:"width,omitempty"`
	Height    int    `json:"height,omitempty"`
}

func (a *App) showTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.ShowTurnFiles
	if err := toolRequest("file_show", args, &q); err != nil {
		return "", err
	}
	if len(q.GetPaths()) == 0 {
		return "", errors.New("paths: the files to show")
	}
	if named := q.GetSession(); named != "" && named != session && named != a.sessionURI(session) {
		return "", errors.New("an agent shows files in its own session's turn: omit session")
	}
	told, err := a.showTurnFiles(ctx, session, q.GetPaths())
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(map[string]any{"shown": told})
	return string(out), err
}

func (a *App) showTurnFiles(ctx context.Context, session string, paths []string) ([]shownFile, error) {
	told, _, err := a.showTurnFilesFor(ctx, session, paths, "")
	return told, err
}

func (a *App) showTurnFilesFor(ctx context.Context, session string, paths []string, showKey string) ([]shownFile, []byte, error) {
	if !validID(session) {
		return nil, nil, invalid("session id required")
	}
	if len(paths) == 0 {
		return nil, nil, invalid("paths: the files to show")
	}
	if len(paths) > maxShowFiles {
		return nil, nil, invalid(fmt.Sprintf("at most %d files at once", maxShowFiles))
	}
	if a.Uploads == "" {
		return nil, nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no files"}
	}
	a.mu.Lock()
	t := a.active[session]
	a.mu.Unlock()
	if t == nil {
		return nil, nil, &state.Rejection{Code: "not_found", Message: "no turn of this conversation runs"}
	}
	var files []*apppb.Attachment
	var told []shownFile
	for _, p := range paths {
		at, sizes, err := a.showFile(ctx, t.ref.Cwd, p)
		if err != nil {
			return nil, nil, err
		}
		files = append(files, at)
		told = append(told, shownFile{Name: at.GetName(), MediaType: at.GetMediaType(), Size: int64(at.GetSize()), Width: sizes.X, Height: sizes.Y})
	}
	var raw []byte
	err := a.update(ctx, func(tx state.Tx) error {
		if showKey != "" {
			if prev, ok, err := tx.Get(sharePrivate, showKey); err != nil {
				return err
			} else if ok {
				raw = prev
				return nil
			}
		}
		r := t.record
		if len(r.GetShown())+len(files) > maxShown {
			return invalid(fmt.Sprintf("at most %d files a turn", maxShown))
		}
		prevShown := r.Shown
		nextShown := append(make([]*apppb.Attachment, 0, len(prevShown)+len(files)), prevShown...)
		for i, f := range files {
			told[i].Blob = shownBlob(session, r.GetId(), len(nextShown))
			nextShown = append(nextShown, f)
		}
		r.Shown = nextShown
		if err := t.saveRecord(tx, session); err != nil {
			r.Shown = prevShown
			return err
		}
		if showKey != "" {
			b, err := proto.Marshal(shownTurnFilesProto(told))
			if err != nil {
				r.Shown = prevShown
				return err
			}
			if err := tx.Put(sharePrivate, showKey, b); err != nil {
				r.Shown = prevShown
				return err
			}
			raw = b
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return told, raw, nil
}

func shownTurnFilesProto(told []shownFile) *apppb.ShownTurnFiles {
	res := &apppb.ShownTurnFiles{Shown: make([]*apppb.ShownTurnFile, len(told))}
	for i, f := range told {
		res.Shown[i] = &apppb.ShownTurnFile{
			Name:      f.Name,
			MediaType: f.MediaType,
			Size:      uint64(max(f.Size, 0)),
			Blob:      f.Blob,
			Width:     uint32(max(f.Width, 0)),
			Height:    uint32(max(f.Height, 0)),
		}
	}
	return res
}

func turnShowKey(peer keywire.Key, cmdID [16]byte) string {
	h := sha256.New()
	h.Write([]byte("vandra turn show\x00"))
	h.Write(peer[:])
	h.Write(cmdID[:])
	return "turn-show/" + hex.EncodeToString(h.Sum(nil)[:16])
}

func (a *App) turnShowHandler(ctx context.Context, call state.UnlockedCall) error {
	ctx = withActor(WithoutTx(ctx), deviceActor(call.Peer))
	b, err := a.showTurnPayload(ctx, call.Peer, turnShowKey(call.Peer.Key, call.ID), call.Payload)
	if err != nil {
		return err
	}
	return setUnlockedResult(call, b)
}

func (a *App) showTurnPayload(ctx context.Context, peer keywire.Peer, showKey string, args []byte) ([]byte, error) {
	var q apppb.ShowTurnFiles
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed file.show")
	}
	if showKey != "" {
		var saved []byte
		if err := a.update(ctx, func(tx state.Tx) error {
			b, ok, err := tx.Get(sharePrivate, showKey)
			if err == nil && ok {
				saved = b
			}
			return err
		}); err != nil {
			return nil, err
		}
		if len(saved) > 0 {
			return saved, nil
		}
	}
	told, raw, err := a.showTurnFilesFor(ctx, q.GetSession(), q.GetPaths(), showKey)
	if err != nil {
		return nil, err
	}
	if len(raw) > 0 {
		return raw, nil
	}
	return proto.Marshal(shownTurnFilesProto(told))
}

// showFile keeps the file at path, in dir if relative, as an upload,
// returning it and its picture's size, if known.
func (a *App) showFile(ctx context.Context, dir, path string) (*apppb.Attachment, image.Point, error) {
	orig := path
	if !filepath.IsAbs(path) {
		if dir == "" {
			return nil, image.Point{}, invalid(fmt.Sprintf("%s: not an absolute path", orig))
		}
		path = filepath.Join(dir, path)
	}
	path = filepath.Clean(path)
	_, f, info, err := a.openReadable(ctx, path)
	if err != nil {
		var rej *state.Rejection
		switch {
		case errors.As(err, &rej) && rej.Code != "not_found":
			return nil, image.Point{}, &state.Rejection{Code: rej.Code, Message: orig + ": " + rej.Message}
		case rej != nil, errors.Is(err, os.ErrNotExist), errors.Is(err, errNotFile):
			return nil, image.Point{}, invalid(orig + ": " + errorText(err))
		}
		return nil, image.Point{}, fmt.Errorf("%s: %w", orig, err)
	}
	defer func() { _ = f.Close() }()
	blob, size, err := a.up().keepShown(ctx, path, f, info)
	if err != nil {
		var rej *state.Rejection
		if errors.As(err, &rej) {
			return nil, image.Point{}, fmt.Errorf("%s: %s", orig, rej.Message)
		}
		return nil, image.Point{}, fmt.Errorf("%s: %w", orig, err)
	}
	sniffed := sniffFile(f)
	var shape image.Point
	// A file kept by reference is read no further than its start.
	if pictures[sniffed] && strings.HasPrefix(blob, uploadPrefix) {
		shape = pictureFileSize(f)
	}
	return &apppb.Attachment{Blob: blob, Name: filepath.Base(path), MediaType: shownType(path, sniffed), Size: uint64(size)}, shape, nil
}

// errorText is what err says, of a rejection its message alone.
func errorText(err error) string {
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return rej.Message
	}
	return err.Error()
}

// sniff is the media type the start of the file at path says.
func sniff(path string) string {
	f, _, err := openRegular(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	return sniffFile(f)
}

func sniffFile(f *os.File) string {
	head := make([]byte, 512)
	n, _ := f.ReadAt(head, 0)
	return http.DetectContentType(head[:n])
}

// pictureFileSize is the size of the picture f holds, if it says.
func pictureFileSize(f *os.File) image.Point {
	c, _, err := image.DecodeConfig(io.NewSectionReader(f, 0, math.MaxInt64))
	if err != nil {
		return image.Point{}
	}
	return image.Pt(c.Width, c.Height)
}

// shownType is the media type a file shown is told by: its bytes', for a
// picture or video shown; else its name's, but never a picture's or a
// video's its bytes do not bear out.
func shownType(path, sniffed string) string {
	if showable[sniffed] {
		return sniffed
	}
	t := mime.TypeByExtension(filepath.Ext(path))
	if t == "" {
		return sniffed
	}
	if strings.HasPrefix(t, "image/") || strings.HasPrefix(t, "video/") {
		return "application/octet-stream"
	}
	return t
}

// shownBlob names the n-th file shown in a session's turn.
func shownBlob(session, turn string, n int) string {
	return fmt.Sprintf("%s%s/shown/%s/%d", imagePrefix, session, turn, n)
}

// shownAt is the file of those shown in session's turns at "<turn>/<n>",
// and its id among uploads, or among references if ref; nil if there is
// none.
func (a *App) shownAt(ctx context.Context, session, at string) (f *apppb.Attachment, id string, ref bool, err error) {
	if err := a.update(ctx, func(tx state.Tx) error {
		f, err = shownIn(tx, session, at)
		return err
	}); err != nil || f == nil {
		return nil, "", false, err
	}
	if id, ok := shownRef(f); ok {
		return f, id, true, nil
	}
	id, isUpload := strings.CutPrefix(f.GetBlob(), uploadPrefix)
	if !isUpload || !validUpload(id) {
		return nil, "", false, nil
	}
	// A picture or video is served only as what its bytes still say.
	if showable[f.GetMediaType()] && sniff(filepath.Join(a.Uploads, id)) != f.GetMediaType() {
		return nil, "", false, nil
	}
	return f, id, false, nil
}

// shownIn is the file of those shown in session's turns at "<turn>/<n>",
// as tx has it; nil if there is none.
func shownIn(tx state.Tx, session, at string) (*apppb.Attachment, error) {
	turn, n, _ := strings.Cut(at, "/")
	k, err := strconv.Atoi(n)
	if err != nil || k < 0 || k >= maxShown || len(turn) != 16 {
		return nil, nil
	}
	r, ok, err := loadTurn(tx, session, turn)
	if err != nil || !ok || k >= len(r.GetShown()) {
		return nil, err
	}
	return proto.CloneOf(r.GetShown()[k]), nil
}

// shownRef is the id of the reference f is kept as, if it is one.
func shownRef(f *apppb.Attachment) (string, bool) {
	id, ok := strings.CutPrefix(f.GetBlob(), refPrefix)
	return id, ok && validUpload(id)
}

// shownName is the session of a shown file's blob name, and where it is
// among the session's turns, "<turn>/<n>": one name for each file, n
// without leading zeros, so no two rows of prepares are of one name.
func shownName(name string) (session, at string, ok bool) {
	session, rest, _ := strings.Cut(strings.TrimPrefix(name, imagePrefix), "/")
	at, ok = strings.CutPrefix(rest, "shown/")
	turn, n, _ := strings.Cut(at, "/")
	k, err := strconv.Atoi(n)
	ok = ok && strings.HasPrefix(name, imagePrefix) && validID(session) &&
		err == nil && k >= 0 && k < maxShown && strconv.Itoa(k) == n && validTurn(turn)
	return session, at, ok
}

// validTurn says whether id is a turn's id, as turnID writes it.
func validTurn(id string) bool {
	if len(id) != 16 {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// openShown streams the file at "<turn>/<n>" of those shown in session's
// turns from disk, whatever its size: its copy, or the file where it is.
func (a *App) openShown(ctx context.Context, session, at string) (state.BlobReader, bool, error) {
	f, id, ref, err := a.shownAt(ctx, session, at)
	if err != nil || f == nil {
		return nil, false, err
	}
	if ref {
		return a.up().openRef(ctx, id)
	}
	return a.up().open(ctx, id)
}

// shownFileData reads whole the picture or video at "<turn>/<n>" of those
// shown in session's turns, to make it smaller, or nil: a file larger
// than maxInline is read only as it is kept.
func (a *App) shownFileData(ctx context.Context, session, at string) ([]byte, error) {
	f, id, ref, err := a.shownAt(ctx, session, at)
	if err != nil || f == nil || ref || !showable[f.GetMediaType()] || f.GetSize() > maxInline {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(a.Uploads, id))
	if errors.Is(err, os.ErrNotExist) || len(data) > maxInline {
		return nil, nil
	}
	return data, err
}

// imageBlobs serves the image blobs: files shown, read as kept, streamed
// from disk; the rest, and smaller copies, whole.
type imageBlobs struct{ a *App }

func (s imageBlobs) OpenBlob(ctx context.Context, peer keywire.Peer, name string, variant []byte) (state.BlobReader, bool, error) {
	_, rest, _ := strings.Cut(strings.TrimPrefix(name, imagePrefix), "/")
	if strings.HasPrefix(rest, "shown/") && len(variant) == 0 {
		session, at, ok := shownName(name)
		if !ok {
			return nil, false, nil
		}
		return s.a.openShown(ctx, session, at)
	}
	return wholeBlobs{s.a}.OpenBlob(ctx, peer, name, variant)
}
