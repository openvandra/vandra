package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxShowFiles bounds the files of one call, and maxShown those a
	// turn shows.
	maxShowFiles = 8
	maxShown     = 32
)

// showable are the media types the user is shown: pictures, and videos a
// browser plays.
var showable = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true,
	"video/mp4": true, "video/webm": true,
}

const showDescription = "Show the user files of this machine in the conversation: pictures (PNG, JPEG, GIF, WebP) and videos (MP4, WebM), up to 32 MB each. Use it to give the user what you made, e.g. a screen recording or a screenshot: reading a file does not show it to the user. Paths are absolute or in the conversation's directory."

const showSchema = `{"type":"object","properties":{"paths":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":8,"description":"The files to show, in order."}},"required":["paths"]}`

func (a *App) offerShow() {
	a.offer(Tool{Name: "show_files", Description: showDescription, Schema: json.RawMessage(showSchema)}, a.showTool)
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
	if len(q.Paths) > maxShowFiles {
		return "", fmt.Errorf("at most %d files at once", maxShowFiles)
	}
	if a.Uploads == "" {
		return "", errors.New("this Node keeps no files")
	}
	a.mu.Lock()
	t := a.active[session]
	a.mu.Unlock()
	if t == nil {
		return "", errors.New("no turn of this conversation runs")
	}
	var files []*apppb.Attachment
	var told []shownFile
	for _, p := range q.Paths {
		at, sizes, err := a.showFile(ctx, t.ref.Cwd, p)
		if err != nil {
			return "", fmt.Errorf("%s: %w", p, err)
		}
		files = append(files, at)
		told = append(told, shownFile{Name: at.GetName(), MediaType: at.GetMediaType(), Size: int64(at.GetSize()), Width: sizes.X, Height: sizes.Y})
	}
	err := a.srv.Update(ctx, func(tx state.Tx) error {
		r := t.record
		if len(r.GetShown())+len(files) > maxShown {
			return fmt.Errorf("at most %d files a turn", maxShown)
		}
		for i, f := range files {
			told[i].Blob = shownBlob(session, r.GetId(), len(r.GetShown()))
			r.Shown = append(r.Shown, f)
		}
		return saveTurn(tx, session, r)
	})
	if err != nil {
		return "", err
	}
	out, err := json.Marshal(map[string]any{"shown": told})
	return string(out), err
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
	if info.Size() > maxUpload {
		return nil, image.Point{}, fmt.Errorf("larger than %d MB", maxUpload>>20)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, image.Point{}, err
	}
	t := http.DetectContentType(data)
	if !showable[t] {
		return nil, image.Point{}, fmt.Errorf("%s is not a picture or video shown", t)
	}
	blob, err := a.up().WriteBlob(ctx, keywire.Peer{}, uploadPrefix, data)
	if err != nil {
		return nil, image.Point{}, err
	}
	var size image.Point
	if c, _, err := image.DecodeConfig(bytes.NewReader(data)); err == nil {
		size = image.Pt(c.Width, c.Height)
	}
	return &apppb.Attachment{Blob: blob, Name: filepath.Base(path), MediaType: t, Size: uint64(len(data))}, size, nil
}

// shownBlob names the n-th file shown in a session's turn.
func shownBlob(session, turn string, n int) string {
	return fmt.Sprintf("%s%s/shown/%s/%d", imagePrefix, session, turn, n)
}

// shownFileData reads the file at "<turn>/<n>" of those shown in session's
// turns, or nil.
func (a *App) shownFileData(ctx context.Context, session, at string) ([]byte, error) {
	turn, n, _ := strings.Cut(at, "/")
	k, err := strconv.Atoi(n)
	if err != nil || k < 0 || k >= maxShown || len(turn) != 16 {
		return nil, nil
	}
	var r *apppb.Turn
	var ok bool
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err = loadTurn(tx, session, turn)
		return err
	}); err != nil || !ok || k >= len(r.GetShown()) {
		return nil, err
	}
	f := proto.CloneOf(r.GetShown()[k])
	id, isUpload := strings.CutPrefix(f.GetBlob(), uploadPrefix)
	if !showable[f.GetMediaType()] || !isUpload || !validUpload(id) {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(a.Uploads, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || http.DetectContentType(data) != f.GetMediaType() {
		return nil, err
	}
	return data, nil
}
