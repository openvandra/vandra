package app

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"slices"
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
	sheet := []byte("PK\x03\x04 a spreadsheet's archive")
	for name, data := range map[string][]byte{"rec.mp4": video, "shot.png": picture.Bytes(), "sheet.xlsx": sheet, "fake.png": []byte("plain words")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	got := f.call(sidA, "show_files", map[string]any{"paths": []string{"rec.mp4", filepath.Join(dir, "shot.png"), "sheet.xlsx", "fake.png"}})
	shown, _ := got["shown"].([]any)
	if len(shown) != 4 {
		t.Fatalf("shown: %v", got)
	}
	want := []struct {
		name  string
		kinds []any
		data  []byte
	}{
		{"rec.mp4", []any{"video/mp4"}, video},
		{"shot.png", []any{"image/png"}, picture.Bytes()},
		// Any file shows, to download, typed by its name where the system
		// knows it, else by its bytes; one named a picture its bytes are
		// not is not told as one.
		{"sheet.xlsx", []any{"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "application/zip"}, sheet},
		{"fake.png", []any{"application/octet-stream"}, []byte("plain words")},
	}
	for i, w := range want {
		s := shown[i].(map[string]any)
		if s["name"] != w.name || !slices.Contains(w.kinds, s["type"]) {
			t.Fatalf("shown %d: %v", i, s)
		}
		if data := readBlob(t, f, s["blob"].(string)); !bytes.Equal(data, w.data) {
			t.Fatalf("%s reads as %q", w.name, data)
		}
	}
	if s := shown[1].(map[string]any); s["width"] != float64(3) || s["height"] != float64(2) {
		t.Fatalf("the picture's size: %v", s)
	}

	// Only what was shown is read, and only under its own conversation.
	blob := shown[0].(map[string]any)["blob"].(string)
	for _, name := range []string{
		strings.TrimSuffix(blob, "/0") + "/4",
		strings.Replace(blob, sidA, sidB, 1),
	} {
		if r, ok, _ := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, name, nil); ok {
			_ = r.Close()
			t.Fatalf("%s reads", name)
		}
	}
	// Not a file at all: refused.
	for _, path := range []string{"missing.mp4", dir, "/dev/null"} {
		f.send(sidA, `call show_files {"paths":["`+path+`"]}`)
		f.waitIdle(sidA)
		if said := f.said(sidA); !strings.Contains(said, "error:") {
			t.Fatalf("%s: %q", path, said)
		}
	}
}

// readBlob reads the image blob name as the State serves it: chunk by
// chunk, each checked against its hash.
func readBlob(t *testing.T, f *fixture, name string) []byte {
	t.Helper()
	r, ok, err := (imageBlobs{f.app}).OpenBlob(f.ctx, keywire.Peer{}, name, nil)
	if err != nil || !ok {
		t.Fatalf("%s: %v, %v", name, ok, err)
	}
	defer func() { _ = r.Close() }()
	var out bytes.Buffer
	if err := readChunks(r, func(chunk []byte) { out.Write(chunk) }); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}
