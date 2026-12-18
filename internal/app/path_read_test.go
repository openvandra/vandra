package app

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"testing"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func queryPathRead(t *testing.T, pf *pathFiles, peer keywire.Peer, q *apppb.ReadPath) (*apppb.PathInfo, error) {
	t.Helper()
	raw, err := proto.Marshal(q)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	res, err := (fileReader{pf}).Query(context.Background(), peer, raw)
	if err != nil {
		return nil, err
	}
	var out apppb.PathInfo
	if err := proto.Unmarshal(res, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return &out, nil
}

func TestPathReadFileAndBlob(t *testing.T) {
	dir := t.TempDir()
	txt := filepath.Join(dir, "hello.ts")
	body := []byte("export const answer = 42;\n")
	if err := os.WriteFile(txt, body, 0o600); err != nil {
		t.Fatal(err)
	}
	imgPath := filepath.Join(dir, "pic.png")
	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, image.NewRGBA(image.Rect(0, 0, 12, 8))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(imgPath, pngBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}

	pf := newPathFiles()
	peerA := keywire.Peer{Key: keywire.Key{1}, Role: keywire.RoleMember}
	peerB := keywire.Peer{Key: keywire.Key{2}, Role: keywire.RoleMember}

	info, err := queryPathRead(t, pf, peerA, &apppb.ReadPath{Path: txt})
	if err != nil {
		t.Fatalf("file.read text: %v", err)
	}
	if info.GetKind() != apppb.PathKind_PATH_KIND_FILE || info.GetName() != "hello.ts" || info.GetSize() != uint64(len(body)) {
		t.Fatalf("unexpected info: %+v", info)
	}
	if info.GetBlob() == "" {
		t.Fatal("expected blob handle")
	}

	// Same peer reads exact bytes.
	r, ok, err := (fileBlobs{pf}).OpenBlob(context.Background(), peerA, info.GetBlob(), nil)
	if err != nil || !ok {
		t.Fatalf("OpenBlob: ok=%v err=%v", ok, err)
	}
	defer func() { _ = r.Close() }()
	got := make([]byte, r.Size())
	if _, err := io.ReadFull(io.NewSectionReader(r, 0, int64(r.Size())), got); err != nil {
		t.Fatalf("read blob: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("blob bytes = %q, want %q", got, body)
	}

	// Another peer cannot use peerA's handle.
	if _, ok, err := (fileBlobs{pf}).OpenBlob(context.Background(), peerB, info.GetBlob(), nil); err != nil || ok {
		t.Fatalf("other peer OpenBlob: ok=%v err=%v, want false/nil", ok, err)
	}
	// Non-empty variant is refused.
	if _, ok, err := (fileBlobs{pf}).OpenBlob(context.Background(), peerA, info.GetBlob(), []byte("thumb")); err != nil || ok {
		t.Fatalf("variant OpenBlob: ok=%v err=%v, want false/nil", ok, err)
	}

	// PNG reports dimensions and sniffed media type.
	imgInfo, err := queryPathRead(t, pf, peerA, &apppb.ReadPath{Path: imgPath})
	if err != nil {
		t.Fatalf("file.read png: %v", err)
	}
	if imgInfo.GetMediaType() != "image/png" || imgInfo.GetWidth() != 12 || imgInfo.GetHeight() != 8 {
		t.Fatalf("unexpected image info: %+v", imgInfo)
	}
}

func TestPathReadDirectoryAndValidation(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("aa"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".secret"), []byte("s"), 0o600); err != nil {
		t.Fatal(err)
	}

	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{3}, Role: keywire.RoleMember}

	info, err := queryPathRead(t, pf, peer, &apppb.ReadPath{Path: dir})
	if err != nil {
		t.Fatalf("file.read dir: %v", err)
	}
	if info.GetKind() != apppb.PathKind_PATH_KIND_DIRECTORY {
		t.Fatalf("kind = %v, want directory", info.GetKind())
	}
	if len(info.GetEntries()) != 3 {
		t.Fatalf("entries = %d, want 3 (hidden excluded)", len(info.GetEntries()))
	}
	if info.GetEntries()[0].GetName() != "sub" || info.GetEntries()[0].GetKind() != apppb.PathKind_PATH_KIND_DIRECTORY {
		t.Fatalf("first entry = %+v, want dir sub", info.GetEntries()[0])
	}
	if info.GetEntries()[1].GetName() != "a.txt" || info.GetEntries()[2].GetName() != "b.txt" {
		t.Fatalf("file order = %q, %q", info.GetEntries()[1].GetName(), info.GetEntries()[2].GetName())
	}

	withHidden, err := queryPathRead(t, pf, peer, &apppb.ReadPath{Path: dir, Hidden: true})
	if err != nil {
		t.Fatalf("file.read hidden: %v", err)
	}
	if len(withHidden.GetEntries()) != 4 {
		t.Fatalf("hidden entries = %d, want 4", len(withHidden.GetEntries()))
	}

	for _, tc := range []struct {
		path string
		code string
	}{
		{"", "invalid"},
		{"relative/path", "invalid"},
		{dir + "/../escape", "invalid"},
		{filepath.Join(dir, "missing.txt"), "not_found"},
	} {
		_, err := queryPathRead(t, pf, peer, &apppb.ReadPath{Path: tc.path})
		var rej *state.Rejection
		if !errors.As(err, &rej) || rej.Code != tc.code {
			t.Errorf("path %q: err=%v, want rejection %q", tc.path, err, tc.code)
		}
	}
}

func TestPathFilesHandleBound(t *testing.T) {
	pf := newPathFiles()
	peer := keywire.Key{4}
	first := pf.grant(peer, "/tmp/0")
	for i := 1; i <= maxFileHandles; i++ {
		pf.grant(peer, "/tmp/next")
	}
	if _, ok := pf.lookup(peer, first); ok {
		t.Fatal("oldest handle should have been evicted once cap was exceeded")
	}
}
