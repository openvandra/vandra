package app

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

func TestATurnShowsThePicturesItWasSent(t *testing.T) {
	f := newUploadFixture(t)
	create(f)
	shot, notes := f.upload(pngHead), f.upload([]byte("plant pears"))
	f.must("session.send", &apppb.SendMessage{SessionId: sid, Text: "look", Attachments: []*apppb.Attachment{
		{Blob: notes, Name: "notes.txt", Image: &apppb.Image{Blob: "image/" + sid + "/turn/0000000000000001/0"}},
		{Blob: shot, Name: "shot.png"},
	}})
	<-f.agent.started
	r := f.turnRecord(sid)
	at := r.GetAttachments()
	// A client's image is not taken: only the Node says what shows a file.
	if len(at) != 2 || at[0].GetImage() != nil || at[1].GetImage().GetBlob() == "" || at[1].GetImage().GetMediaType() != "image/png" {
		t.Fatalf("attachments %v", at)
	}
	read := func(name string) []byte {
		t.Helper()
		data, ok, err := f.app.ReadBlob(f.ctx, keywire.Peer{}, name, nil)
		if err != nil || ok != (data != nil) {
			t.Fatalf("%s: %v %v", name, ok, err)
		}
		return data
	}
	picture := at[1].GetImage().GetBlob()
	if !bytes.Equal(read(picture), pngHead) {
		t.Fatal("the picture is not served")
	}
	turn := strings.TrimSuffix(picture, "/1")
	for _, name := range []string{turn + "/0", turn + "/2", turn + "/-1", strings.Replace(turn, r.GetId(), "0000000000000009", 1) + "/1"} {
		if read(name) != nil {
			t.Errorf("%s served", name)
		}
	}
	// A picture the Node let go of shows no more.
	if err := os.Remove(filepath.Join(f.app.Uploads, strings.TrimPrefix(shot, uploadPrefix))); err != nil {
		t.Fatal(err)
	}
	if read(picture) != nil {
		t.Error("a picture let go of is served")
	}
	f.agent.release <- nil
	f.waitIdle(sid)
}
