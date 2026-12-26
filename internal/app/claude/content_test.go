package claude

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func TestContentGivesImagesAndNamesOtherFiles(t *testing.T) {
	dir := t.TempDir()
	file := func(name, mediaType string, data []byte) app.File {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return app.File{Name: name, MediaType: mediaType, Size: int64(len(data)), Path: path}
	}
	shot := file("shot.png", "image/png", []byte("png bytes"))
	notes := file("notes.pdf", "application/pdf", []byte("%PDF"))
	huge := app.File{Name: "huge.png", MediaType: "image/png", Size: maxImage + 1, Path: filepath.Join(dir, "huge.png")}
	vector := file("logo.svg", "text/xml; charset=utf-8", []byte("<svg/>"))

	got, err := content(app.Prompt{Text: "look", Files: []app.File{shot, notes, huge, vector}})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{
		map[string]any{"type": "image", "source": map[string]any{
			"type": "base64", "media_type": "image/png", "data": base64.StdEncoding.EncodeToString([]byte("png bytes")),
		}},
		map[string]any{"type": "text", "text": "look\n\n[Attached: " + notes.Path + "]\n[Attached: " + huge.Path + "]\n[Attached: " + vector.Path + "]"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("content\n%v\nwant\n%v", got, want)
	}
	// Text alone, or files only by path, stay a string.
	if got, _ := content(app.Prompt{Text: "hi"}); got != "hi" {
		t.Fatalf("text alone: %v", got)
	}
	if got, _ := content(app.Prompt{Files: []app.File{notes}}); got != "[Attached: "+notes.Path+"]" {
		t.Fatalf("a file alone: %v", got)
	}
	// An image alone has no text block.
	if got, _ := content(app.Prompt{Files: []app.File{shot}}); len(got.([]any)) != 1 {
		t.Fatalf("an image alone: %v", got)
	}
	// A file gone is an error, not an empty message.
	if _, err := content(app.Prompt{Files: []app.File{{Name: "x.png", MediaType: "image/png", Size: 1, Path: filepath.Join(dir, "gone")}}}); err == nil {
		t.Fatal("a missing image was sent")
	}
}

func TestImagesSitInTheTextAndAreReadBackThere(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(path, []byte("png bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	shot := app.File{Name: "shot.png", MediaType: "image/png", Size: int64(len([]byte("png bytes"))), Path: path, At: len("look at ")}
	got, err := content(app.Prompt{Text: "look at this", Files: []app.File{shot}})
	if err != nil {
		t.Fatal(err)
	}
	blocks := got.([]any)
	if len(blocks) != 3 || blocks[0].(map[string]any)["text"] != "look at " || blocks[1].(map[string]any)["type"] != "image" || blocks[2].(map[string]any)["text"] != "this" {
		t.Fatalf("blocks %v", blocks)
	}
	line, _ := json.Marshal(map[string]any{"type": "user", "uuid": "u1", "message": map[string]any{"role": "user", "content": blocks}})
	items, err := (&Agent{}).Project(line)
	if err != nil || len(items) != 1 {
		t.Fatalf("project %v %v", items, err)
	}
	u := items[0].GetUser()
	if u.GetText() != "look at this" || len(u.GetImages()) != 1 || u.GetImages()[0].GetAt() != uint32(shot.At) {
		t.Fatalf("read back %q at %v", u.GetText(), u.GetImages())
	}
}
