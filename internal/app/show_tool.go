package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	turnShowCommand = "turn.show"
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

var showDescription = fmt.Sprintf("Show the user files of this machine in the conversation: any file, of any size. Pictures (PNG, JPEG, GIF, WebP) and videos (MP4, WebM) show in the conversation; any other file (a document, a spreadsheet, an archive) shows as one the user can download or open. A large file (over %d MB) is not copied, nor read when shown: it is read only when the user downloads it, from where it is, so leave it in place, unchanged; moved or changed, it can no longer be downloaded. Use it to give the user what you made, e.g. a report, a screen recording or a screenshot: reading a file does not show it to the user. Paths are absolute or in the conversation's directory.", maxUploads/4>>20)

const showSchema = `{"type":"object","properties":{"paths":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":8,"description":"The files to show, in order."}},"required":["paths"]}`

func (a *App) offerShow() {
	a.offer(Tool{Name: "turn_show", Description: showDescription, Schema: json.RawMessage(showSchema)}, a.showTool)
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
	var q struct {
		Paths []string `json:"paths"`
	}
	if err := json.Unmarshal(args, &q); err != nil || len(q.Paths) == 0 {
		return "", errors.New("paths: the files to show")
	}
	told, err := a.showTurnFiles(ctx, session, q.Paths)
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(map[string]any{"shown": told})
	return string(out), err
}

func (a *App) showTurnFiles(ctx context.Context, session string, paths []string) ([]shownFile, error) {
	if !validID(session) {
		return nil, invalid("session id required")
	}
	if len(paths) == 0 {
		return nil, invalid("paths: the files to show")
	}
	if len(paths) > maxShowFiles {
		return nil, invalid(fmt.Sprintf("at most %d files at once", maxShowFiles))
	}
	if a.Uploads == "" {
		return nil, &state.Rejection{Code: "unavailable", Message: "this Node keeps no files"}
	}
	a.mu.Lock()
	t := a.active[session]
	a.mu.Unlock()
	if t == nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no turn of this conversation runs"}
	}
	var files []*apppb.Attachment
	var told []shownFile
	for _, p := range paths {
		at, sizes, err := a.showFile(ctx, t.ref.Cwd, p)
		if err != nil {
			return nil, invalid(fmt.Sprintf("%s: %s", p, err.Error()))
		}
		files = append(files, at)
		told = append(told, shownFile{Name: at.GetName(), MediaType: at.GetMediaType(), Size: int64(at.GetSize()), Width: sizes.X, Height: sizes.Y})
	}
	err := a.update(ctx, func(tx state.Tx) error {
		r := t.record
		if len(r.GetShown())+len(files) > maxShown {
			return invalid(fmt.Sprintf("at most %d files a turn", maxShown))
		}
		for i, f := range files {
			told[i].Blob = shownBlob(session, r.GetId(), len(r.GetShown()))
			r.Shown = append(r.Shown, f)
		}
		return saveTurn(tx, session, r)
	})
	if err != nil {
		return nil, err
	}
	return told, nil
}

type turnShower struct{ a *App }

func (h turnShower) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if !device(peer) {
		return nil, &state.Rejection{Code: "forbidden", Message: "only the Network's devices may show turn files"}
	}
	var q apppb.ShowTurnFiles
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed turn.show")
	}
	told, err := h.a.showTurnFiles(ctx, q.GetSession(), q.GetPaths())
	if err != nil {
		return nil, err
	}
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
	return proto.Marshal(res)
}

// showFile keeps the file at path, in dir if relative, as an upload,
// returning it and its picture's size, if known.
func (a *App) showFile(ctx context.Context, dir, path string) (*apppb.Attachment, image.Point, error) {
	if !filepath.IsAbs(path) {
		if dir == "" {
			return nil, image.Point{}, errors.New("not an absolute path")
		}
		path = filepath.Join(dir, path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, image.Point{}, err
	}
	if !info.Mode().IsRegular() {
		return nil, image.Point{}, errors.New("not a file")
	}
	blob, size, err := a.up().show(ctx, path)
	if err != nil {
		return nil, image.Point{}, err
	}
	sniffed := sniff(path)
	var shape image.Point
	// A file kept by reference is read no further than its start.
	if pictures[sniffed] && strings.HasPrefix(blob, uploadPrefix) {
		shape = pictureSize(path)
	}
	return &apppb.Attachment{Blob: blob, Name: filepath.Base(path), MediaType: shownType(path, sniffed), Size: uint64(size)}, shape, nil
}

// sniff is the media type the start of the file at path says.
func sniff(path string) string {
	f, _, err := openRegular(path)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return http.DetectContentType(head[:n])
}

// pictureSize is the size of the picture at path, if it says.
func pictureSize(path string) image.Point {
	f, _, err := openRegular(path)
	if err != nil {
		return image.Point{}
	}
	defer func() { _ = f.Close() }()
	c, _, err := image.DecodeConfig(f)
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
		return a.up().openRef(id)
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
