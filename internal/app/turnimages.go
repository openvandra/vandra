package app

import (
	"context"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// turnImageBlob names the n-th file sent to start a session's turn, served
// while it is a picture the Node still has: a client shows it before the
// agent's transcript holds the message.
func turnImageBlob(session, turn string, n int) string {
	return fmt.Sprintf("%s%s/turn/%s/%d", imagePrefix, session, turn, n)
}

// turnImage reads the picture at "<turn>/<n>" of session's turns, or nil.
func (a *App) turnImage(ctx context.Context, session, at string) ([]byte, error) {
	turn, n, _ := strings.Cut(at, "/")
	k, err := strconv.Atoi(n)
	if err != nil || k < 0 || k >= maxAttachments || len(turn) != 16 {
		return nil, nil
	}
	var r *apppb.Turn
	var ok bool
	if err := a.srv.Update(ctx, func(tx state.Tx) error {
		r, ok, err = loadTurn(tx, session, turn)
		return err
	}); err != nil || !ok || k >= len(r.GetAttachments()) {
		return nil, err
	}
	att := r.GetAttachments()[k]
	id, isUpload := strings.CutPrefix(att.GetBlob(), uploadPrefix)
	if !pictures[att.GetMediaType()] || !isUpload || !validUpload(id) || a.Uploads == "" {
		return nil, nil
	}
	data, err := os.ReadFile(filepath.Join(a.Uploads, id))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || picture(data) == "" {
		return nil, err
	}
	return data, nil
}

// shown is sent as a turn's record keeps it, each picture with the image
// that shows it.
func (a *App) shown(session, turn string, sent []*apppb.Attachment) []*apppb.Attachment {
	out := make([]*apppb.Attachment, len(sent))
	for n, at := range sent {
		out[n] = proto.CloneOf(at)
		if !pictures[at.GetMediaType()] {
			continue
		}
		im := &apppb.Image{MediaType: at.GetMediaType(), Size: at.GetSize(), Blob: turnImageBlob(session, turn, n)}
		if f, err := os.Open(filepath.Join(a.Uploads, strings.TrimPrefix(at.GetBlob(), uploadPrefix))); err == nil {
			if c, _, err := image.DecodeConfig(f); err == nil && c.Width > 0 && c.Height > 0 {
				im.Width, im.Height = uint32(min(c.Width, 1<<30)), uint32(min(c.Height, 1<<30))
			}
			_ = f.Close()
		}
		out[n].Image = im
	}
	return out
}
