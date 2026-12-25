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

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func queryPathRead(t *testing.T, a *App, pf *pathFiles, peer keywire.Peer, q *apppb.ReadPath) (*apppb.PathInfo, error) {
	t.Helper()
	raw, err := proto.Marshal(q)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	res, err := (fileReader{a, pf}).Query(context.Background(), peer, raw)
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

	info, err := queryPathRead(t, nil, pf, peerA, &apppb.ReadPath{Path: txt})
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
	r, ok, err := (fileBlobs{nil, pf}).OpenBlob(context.Background(), peerA, info.GetBlob(), nil)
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
	if _, ok, err := (fileBlobs{nil, pf}).OpenBlob(context.Background(), peerB, info.GetBlob(), nil); err != nil || ok {
		t.Fatalf("other peer OpenBlob: ok=%v err=%v, want false/nil", ok, err)
	}
	// Non-empty variant is refused.
	if _, ok, err := (fileBlobs{nil, pf}).OpenBlob(context.Background(), peerA, info.GetBlob(), []byte("thumb")); err != nil || ok {
		t.Fatalf("variant OpenBlob: ok=%v err=%v, want false/nil", ok, err)
	}

	// PNG reports dimensions and sniffed media type.
	imgInfo, err := queryPathRead(t, nil, pf, peerA, &apppb.ReadPath{Path: imgPath})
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

	info, err := queryPathRead(t, nil, pf, peer, &apppb.ReadPath{Path: dir})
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

	withHidden, err := queryPathRead(t, nil, pf, peer, &apppb.ReadPath{Path: dir, Hidden: true})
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
		_, err := queryPathRead(t, nil, pf, peer, &apppb.ReadPath{Path: tc.path})
		var rej *state.Rejection
		if !errors.As(err, &rej) || rej.Code != tc.code {
			t.Errorf("path %q: err=%v, want rejection %q", tc.path, err, tc.code)
		}
	}
}

func TestPathReadRequiresPermanentDevice(t *testing.T) {
	dir := t.TempDir()
	txt := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(txt, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	devices := newFakeDevices()
	a := &App{Devices: devices}
	pf := newPathFiles()

	perm := keywire.Peer{Key: keywire.Key{10}, Role: keywire.RoleMember}
	temp := keywire.Peer{Key: keywire.Key{11}, Role: keywire.RoleMember}
	removed := keywire.Peer{Key: keywire.Key{12}, Role: keywire.RoleMember}
	guest := keywire.Peer{Key: keywire.Key{13}, Role: keywire.RoleGuest, Guest: &keywire.GuestPeer{}}

	devices.stand(perm.Key.String(), "member")
	devices.stand(temp.Key.String(), "temporary")

	for name, peer := range map[string]keywire.Peer{
		"temporary": temp,
		"removed":   removed,
		"guest":     guest,
	} {
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: txt}); rejectionCode(err) != "forbidden" {
			t.Errorf("file.read by %s: err=%v, want forbidden", name, err)
		}
	}

	// Permanent device inspects the file and gets a handle.
	info, err := queryPathRead(t, a, pf, perm, &apppb.ReadPath{Path: txt})
	if err != nil {
		t.Fatalf("permanent file.read: %v", err)
	}

	// Downgrading the device to temporary before OpenBlob blocks streaming.
	devices.stand(perm.Key.String(), "temporary")
	if _, _, err := (fileBlobs{a, pf}).OpenBlob(context.Background(), perm, info.GetBlob(), nil); rejectionCode(err) != "forbidden" {
		t.Fatalf("OpenBlob after downgrade: err=%v, want forbidden", err)
	}

	// Removing the device from the roster also blocks streaming.
	devices.stand(perm.Key.String(), "")
	if _, _, err := (fileBlobs{a, pf}).OpenBlob(context.Background(), perm, info.GetBlob(), nil); rejectionCode(err) != "forbidden" {
		t.Fatalf("OpenBlob after removal: err=%v, want forbidden", err)
	}

	// Guest is rejected on OpenBlob as well.
	if _, _, err := (fileBlobs{a, pf}).OpenBlob(context.Background(), guest, info.GetBlob(), nil); rejectionCode(err) != "forbidden" {
		t.Fatalf("OpenBlob by guest: err=%v, want forbidden", err)
	}
}

func TestPathReadBlocksSensitivePathsAndSymlinks(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	stateDir := filepath.Join(root, "node-state")
	scratchDir := filepath.Join(stateDir, "scratch")
	workDir := filepath.Join(root, "work")

	sensitive := []string{
		filepath.Join(stateDir, "identity.key"),
		filepath.Join(stateDir, "secrets", "openai"),
		filepath.Join(stateDir, "cloudflare.json"),
		filepath.Join(home, ".ssh", "id_ed25519"),
		filepath.Join(home, ".claude", "credentials.json"),
		filepath.Join(home, ".claude.json"),
		filepath.Join(home, ".codex", "auth.json"),
		filepath.Join(home, ".config", "vandra", "config.json"),
	}
	for _, p := range sensitive {
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("secret"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(scratchDir, 0o700); err != nil {
		t.Fatal(err)
	}
	scratchFile := filepath.Join(scratchDir, "ok.txt")
	if err := os.WriteFile(scratchFile, []byte("scratch"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(workDir, 0o700); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(workDir, "readme.md")
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := &App{
		Home:           home,
		StateDir:       stateDir,
		Scratch:        scratchDir,
		Secrets:        filepath.Join(stateDir, "secrets"),
		CloudflareFile: filepath.Join(stateDir, "cloudflare.json"),
	}
	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{20}, Role: keywire.RoleMember}

	for i, target := range sensitive {
		// Direct access is refused.
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: target}); rejectionCode(err) != "forbidden" {
			t.Errorf("direct %s: err=%v, want forbidden", target, err)
		}
		// Symlink alias inside an allowed workspace is also refused.
		link := filepath.Join(workDir, "alias-"+string(rune('a'+i)))
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: link}); rejectionCode(err) != "forbidden" {
			t.Errorf("symlink %s -> %s: err=%v, want forbidden", link, target, err)
		}
	}

	// Listing workDir omits symlink aliases pointing to blocked files.
	listing, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: workDir})
	if err != nil {
		t.Fatalf("list workDir: %v", err)
	}
	if len(listing.GetEntries()) != 1 || listing.GetEntries()[0].GetName() != "readme.md" {
		t.Fatalf("workDir entries = %+v, want only readme.md", listing.GetEntries())
	}

	// Scratch under StateDir remains readable.
	if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: scratchFile}); err != nil {
		t.Fatalf("scratch file should be readable: %v", err)
	}
}

func TestPathReadDefaultStateWorktrees(t *testing.T) {
	home := t.TempDir()
	stateDir := filepath.Join(home, ".config", "vandra")
	worktrees := filepath.Join(stateDir, "worktrees")
	if err := os.MkdirAll(worktrees, 0o700); err != nil {
		t.Fatal(err)
	}
	a := &App{Home: home, StateDir: stateDir, Worktrees: worktrees}
	peer := keywire.Peer{Key: keywire.Key{21}, Role: keywire.RoleMember}
	pf := newPathFiles()
	if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: worktrees}); err != nil {
		t.Fatalf("list managed worktrees: %v", err)
	}
	if _, err := queryPathRead(t, a, pf, peer, &apppb.ReadPath{Path: stateDir}); rejectionCode(err) != "forbidden" {
		t.Fatalf("list private state: %v, want forbidden", err)
	}
}

func TestPathReadRejectsReplacedFileOnOpenBlob(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.txt")
	if err := os.WriteFile(path, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}

	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{30}, Role: keywire.RoleMember}

	info, err := queryPathRead(t, nil, pf, peer, &apppb.ReadPath{Path: path})
	if err != nil {
		t.Fatalf("file.read: %v", err)
	}

	// Atomically replace the file with a different inode of the same length.
	other := filepath.Join(dir, "other.txt")
	if err := os.WriteFile(other, []byte("REPLACED"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}

	if _, _, err := (fileBlobs{nil, pf}).OpenBlob(context.Background(), peer, info.GetBlob(), nil); rejectionCode(err) != "gone" {
		t.Fatalf("OpenBlob after replacement: err=%v, want gone", err)
	}
}

func TestPathReadBlobSizeLimitAndHashCache(t *testing.T) {
	dir := t.TempDir()
	small := filepath.Join(dir, "small.bin")
	if err := os.WriteFile(small, []byte("12345678"), 0o600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(dir, "big.bin")
	if err := os.WriteFile(big, bytes.Repeat([]byte("x"), 64), 0o600); err != nil {
		t.Fatal(err)
	}

	origLimit := maxFileBlobBytes
	maxFileBlobBytes = 32
	t.Cleanup(func() { maxFileBlobBytes = origLimit })

	hashCalls := 0
	origHash := hashPathBlob
	hashPathBlob = func(ctx context.Context, r io.ReaderAt, size uint64, chunk int) ([32]byte, [][32]byte, error) {
		hashCalls++
		return origHash(ctx, r, size, chunk)
	}
	t.Cleanup(func() { hashPathBlob = origHash })

	pf := newPathFiles()
	peer := keywire.Peer{Key: keywire.Key{40}, Role: keywire.RoleMember}

	// Oversized file is refused at OpenBlob.
	bigInfo, err := queryPathRead(t, nil, pf, peer, &apppb.ReadPath{Path: big})
	if err != nil {
		t.Fatalf("file.read big: %v", err)
	}
	if _, _, err := (fileBlobs{nil, pf}).OpenBlob(context.Background(), peer, bigInfo.GetBlob(), nil); rejectionCode(err) != "too_large" {
		t.Fatalf("OpenBlob oversized: err=%v, want too_large", err)
	}

	// Opening an unchanged file twice hashes it only once.
	smallInfo, err := queryPathRead(t, nil, pf, peer, &apppb.ReadPath{Path: small})
	if err != nil {
		t.Fatalf("file.read small: %v", err)
	}
	for range 2 {
		r, ok, err := (fileBlobs{nil, pf}).OpenBlob(context.Background(), peer, smallInfo.GetBlob(), nil)
		if err != nil || !ok {
			t.Fatalf("OpenBlob small: ok=%v err=%v", ok, err)
		}
		_ = r.Close()
	}
	if hashCalls != 1 {
		t.Fatalf("hashCalls = %d, want 1 (second OpenBlob should hit cache)", hashCalls)
	}
}

func TestPathFilesHandleBound(t *testing.T) {
	pf := newPathFiles()
	peer := keywire.Key{4}
	first := pf.grant(peer, fileRef{Path: "/tmp/0"})
	for i := 1; i <= maxFileHandles; i++ {
		pf.grant(peer, fileRef{Path: "/tmp/next"})
	}
	if _, ok := pf.lookup(peer, first); ok {
		t.Fatal("oldest handle should have been evicted once cap was exceeded")
	}
}
