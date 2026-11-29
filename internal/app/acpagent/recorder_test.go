package acpagent

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"testing"

	"github.com/Bowl42/vandra/internal/app/acp"
)

// A replay of many pictures in one message keeps them within the bounds a
// prompt's pictures have, by bytes and by count.
func TestAReplayedMessagesPicturesAreBounded(t *testing.T) {
	var buf bytes.Buffer
	r := newRecorder(&Agent{}, &buf, nil)
	chunk := func(size int) {
		c, _ := json.Marshal(acp.ContentBlock{Type: "image", MimeType: "image/png", Data: base64.StdEncoding.EncodeToString(make([]byte, size))})
		r.update(acp.SessionUpdate{SessionUpdate: acp.UpdateUserChunk, Content: c})
	}
	for range 4 {
		chunk(maxImages / 3)
	}
	for range 2 * maxMessageImages {
		chunk(1)
	}
	if err := r.finish(); err != nil {
		t.Fatal(err)
	}
	var l line
	if err := json.Unmarshal(buf.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, im := range l.Images {
		total += len(im.Data)
	}
	if total > maxImages || len(l.Images) > maxMessageImages || len(l.Images) == 0 {
		t.Fatalf("%d pictures, %d bytes", len(l.Images), total)
	}
}
