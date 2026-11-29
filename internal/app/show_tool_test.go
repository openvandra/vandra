package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
)

func TestAnAgentShowsTheUserItsFiles(t *testing.T) {
	f, _ := newMessagingFixture(t, func(a *App) { a.Uploads = t.TempDir() })
	dir := f.session(sidA).GetCwd()
	// The start of an MP4: its file type box.
	video := append([]byte("\x00\x00\x00\x18ftypmp42\x00\x00\x00\x00mp42isom"), make([]byte, 64)...)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 3, 2))); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"rec.mp4": video, "shot.png": picture.Bytes(), "notes.txt": []byte("plain words")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := f.call(sidA, "show_files", map[string]any{"paths": []string{"rec.mp4", filepath.Join(dir, "shot.png")}})
	shown, _ := got["shown"].([]any)
	if len(shown) != 2 {
		t.Fatalf("shown: %v", got)
	}
	want := []struct {
		name, kind string
		data       []byte
	}{{"rec.mp4", "video/mp4", video}, {"shot.png", "image/png", picture.Bytes()}}
	for i, w := range want {
		s := shown[i].(map[string]any)
		if s["name"] != w.name || s["type"] != w.kind {
			t.Fatalf("shown %d: %v", i, s)
		}
		data, ok, err := f.app.ReadBlob(f.ctx, keywire.Peer{}, s["blob"].(string), nil)
		if err != nil || !ok || !bytes.Equal(data, w.data) {
			t.Fatalf("%s reads as %d bytes, %v, %v", w.name, len(data), ok, err)
		}
	}
	if s := shown[1].(map[string]any); s["width"] != float64(3) || s["height"] != float64(2) {
		t.Fatalf("the picture's size: %v", s)
	}

	// Only what was shown is read, and only under its own conversation.
	blob := shown[0].(map[string]any)["blob"].(string)
	for _, name := range []string{
		strings.TrimSuffix(blob, "/0") + "/2",
		strings.Replace(blob, sidA, sidB, 1),
	} {
		if _, ok, _ := f.app.ReadBlob(f.ctx, keywire.Peer{}, name, nil); ok {
			t.Fatalf("%s reads", name)
		}
	}
	// Not a picture or a video, nor a file at all: refused.
	for _, path := range []string{"notes.txt", "missing.mp4", dir} {
		f.send(sidA, `call show_files {"paths":["`+path+`"]}`)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, "error:") {
			t.Fatalf("%s: %q", path, said)
		}
	}
}
