package app

import (
	"context"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	keywire "github.com/openvandra/keywire/go"
)

const (
	// maxLiveImages bounds the image bytes a turn keeps for its live items;
	// beyond it, images show from the transcript once the turn ends.
	maxLiveImages = 256 << 20
)

// imageBlob names the n-th image of the item at offset of session's
// transcript at epoch.
func imageBlob(session string, epoch []byte, offset uint64, n int) string {
	return fmt.Sprintf("%s%s/%x/%d/%d", imagePrefix, session, epoch, offset, n)
}

// liveBlob names the n-th image of session's live item.
func liveBlob(session string, n int, item string) string {
	return fmt.Sprintf("%s%s/live/%d/%s", imagePrefix, session, n, item)
}

// ReadBlob serves the images of sessions' items. A non-empty variant asks
// for a copy no wider nor taller than the pixel side it names.
func (a *App) ReadBlob(ctx context.Context, _ keywire.Peer, name string, variant []byte) ([]byte, bool, error) {
	session, rest, _ := strings.Cut(strings.TrimPrefix(name, imagePrefix), "/")
	if !validID(session) {
		return nil, false, nil
	}
	where, at, _ := strings.Cut(rest, "/")
	var data []byte
	switch where {
	case "live":
		data = a.liveImage(session, name)
	case "turn":
		var err error
		if data, err = a.turnImage(ctx, session, at); err != nil {
			return nil, false, err
		}
	case "shown":
		var err error
		if data, err = a.shownFileData(ctx, session, at); err != nil {
			return nil, false, err
		}
	default:
		var err error
		if data, err = a.transcripts.image(ctx, session, where, at); err != nil {
			return nil, false, err
		}
	}
	if data != nil {
		if side := fitVariant(variant); side > 0 {
			data = a.imageFit.fit(ctx, name, data, side)
		}
	}
	return data, data != nil, nil
}

// fitVariant reads the pixel side a blob read's variant asks for, or 0 for
// the picture as it is: the variant is the side in decimal ASCII.
func fitVariant(variant []byte) int {
	if len(variant) == 0 {
		return 0
	}
	side, err := strconv.Atoi(string(variant))
	if err != nil || side <= 0 {
		return 0
	}
	return side
}

// keepLive keeps the bytes of an image of t's live item, within the turn's
// bound.
func (a *App) keepLive(t *turn, item, name string, data []byte) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t.imageBytes+len(data) > maxLiveImages {
		return false
	}
	if t.images == nil {
		t.images, t.imagesOf = map[string][]byte{}, map[string][]string{}
	}
	t.images[name] = data
	t.imagesOf[item] = append(t.imagesOf[item], name)
	t.imageBytes += len(data)
	return true
}

// dropLive lets go of the images of t's live item.
func (a *App) dropLive(t *turn, item string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, name := range t.imagesOf[item] {
		t.imageBytes -= len(t.images[name])
		delete(t.images, name)
	}
	delete(t.imagesOf, item)
}

func (a *App) liveImage(session, name string) []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t := a.active[session]; t != nil {
		return t.images[name]
	}
	return nil
}

// image returns the bytes of the image at "offset/n" of session's
// transcript at epoch, given in hex, or nil if there is none.
func (t *transcripts) image(ctx context.Context, session, epoch, at string) ([]byte, error) {
	o, n, _ := strings.Cut(at, "/")
	offset, err1 := strconv.ParseUint(o, 10, 64)
	k, err2 := strconv.Atoi(n)
	if err1 != nil || err2 != nil || k < 0 {
		return nil, nil
	}
	x, err := t.index(ctx, session)
	if err != nil || x == nil {
		return nil, err
	}
	return x.image(epoch, offset, k)
}

func (x *index) image(epoch string, offset uint64, n int) ([]byte, error) {
	defer x.lock("image")()
	if offset >= x.head() {
		if err := x.refresh(context.Background()); err != nil {
			return nil, err
		}
	}
	if epoch != hex.EncodeToString(x.epoch) || offset < x.start() || offset >= x.head() {
		return nil, nil
	}
	// The lines are read without their images' bytes up to the item's,
	// which alone is read again with them.
	lines, first, err := x.readsFrom(offset)
	if err != nil {
		return nil, err
	}
	for {
		got, err := lines.next()
		if err != nil {
			return nil, err
		}
		// The lines read come from one segment, ending where it stands.
		at := lines.pos
		for _, line := range got {
			at -= line.Size
		}
		for _, line := range got {
			if offset >= first+uint64(len(line.Items)) {
				first += uint64(len(line.Items))
				at += line.Size
				continue
			}
			k := int(offset - first)
			if n >= len(images(line.Items[k])) {
				return nil, nil
			}
			return x.lineImage(lines.seg, at, k, n)
		}
	}
}

// lineImage reads the bytes of the n-th image of the k-th item of the line
// at byte at of segment seg, or nil if it is not a picture.
func (x *index) lineImage(seg int, at int64, k, n int) ([]byte, error) {
	got, err := readRange(x.agent, LineRange{Path: x.segs[seg].path, From: at, To: x.end(seg), Lines: 1, Images: true}, true, nil)
	if err != nil || len(got) == 0 || k >= len(got[0].Items) {
		return nil, err
	}
	ims := images(got[0].Items[k])
	if n >= len(ims) {
		return nil, nil
	}
	data := ims[n].GetData()
	if picture(data) == "" {
		return nil, nil
	}
	return data, nil
}
