package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	fileReadQuery  = "file.read"
	filePrefix     = "file/"
	maxFileHandles = 256
)

type pathLimits struct {
	entries, scan int
}

var pathReadLimits = pathLimits{entries: 500, scan: 50_000}

type fileHandle struct {
	id   string
	peer keywire.Key
	path string
}

// pathFiles keeps a bounded ring of handles issued by file.read so each
// opened file can be streamed as a blob under file/<id> by the peer that
// inspected it.
type pathFiles struct {
	mu    sync.Mutex
	byID  map[string]fileHandle
	order []string
}

func newPathFiles() *pathFiles {
	return &pathFiles{byID: make(map[string]fileHandle)}
}

func (p *pathFiles) grant(peer keywire.Key, path string) string {
	var raw [16]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byID == nil {
		p.byID = make(map[string]fileHandle)
	}
	if len(p.order) >= maxFileHandles {
		evict := p.order[0]
		p.order = p.order[1:]
		delete(p.byID, evict)
	}
	p.byID[id] = fileHandle{id: id, peer: peer, path: path}
	p.order = append(p.order, id)
	return filePrefix + id
}

func (p *pathFiles) lookup(peer keywire.Key, name string) (string, bool) {
	id, ok := strings.CutPrefix(name, filePrefix)
	if !ok || len(id) != 32 {
		return "", false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.byID[id]
	if !ok || h.peer != peer {
		return "", false
	}
	return h.path, true
}

// fileReader answers the "file.read" query.
type fileReader struct{ files *pathFiles }

func (h fileReader) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ReadPath
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed file.read query")
	}
	path := q.GetPath()
	if !cleanAbs(path) {
		return nil, invalid("path must be an absolute, clean path")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no file or directory at " + truncate(path, 256)}
	}
	if info.IsDir() {
		out, err := listPathDir(ctx, path, q.GetHidden(), pathReadLimits)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(out)
	}
	if !info.Mode().IsRegular() {
		return nil, &state.Rejection{Code: "not_found", Message: "not a file or directory: " + truncate(path, 256)}
	}
	sniffed := sniff(path)
	var width, height uint32
	if pictures[sniffed] {
		shape := pictureSize(path)
		width = uint32(max(shape.X, 0))
		height = uint32(max(shape.Y, 0))
	}
	out := &apppb.PathInfo{
		Path:       path,
		Name:       filepath.Base(path),
		Kind:       apppb.PathKind_PATH_KIND_FILE,
		Size:       uint64(max(info.Size(), 0)),
		MediaType:  shownType(path, sniffed),
		ModifiedMs: info.ModTime().UnixMilli(),
		Blob:       h.files.grant(peer.Key, path),
		Width:      width,
		Height:     height,
	}
	return proto.Marshal(out)
}

func listPathDir(ctx context.Context, path string, hidden bool, limits pathLimits) (*apppb.PathInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no directory at " + truncate(path, 256)}
	}
	defer func() { _ = f.Close() }()
	st, err := f.Stat()
	if err != nil || !st.IsDir() {
		return nil, &state.Rejection{Code: "not_found", Message: "not a directory: " + truncate(path, 256)}
	}
	path = realDir(path)
	out := &apppb.PathInfo{
		Path:       path,
		Name:       filepath.Base(path),
		Kind:       apppb.PathKind_PATH_KIND_DIRECTORY,
		ModifiedMs: st.ModTime().UnixMilli(),
	}
	if parent := filepath.Dir(path); parent != path {
		out.Parent = parent
	}
	seen := 0
	for !out.Partial {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		entries, err := f.ReadDir(dirsChunk)
		for _, e := range entries {
			seen++
			if seen > limits.scan {
				out.Partial = true
				break
			}
			name := e.Name()
			if !hidden && strings.HasPrefix(name, ".") || !utf8.ValidString(name) {
				continue
			}
			entry, ok := pathEntry(path, e)
			if !ok {
				continue
			}
			if len(out.Entries) == limits.entries {
				out.Partial = true
				break
			}
			out.Entries = append(out.Entries, entry)
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			out.Partial = true
		}
	}
	slices.SortFunc(out.Entries, func(x, y *apppb.PathEntry) int {
		xDir := x.GetKind() == apppb.PathKind_PATH_KIND_DIRECTORY
		yDir := y.GetKind() == apppb.PathKind_PATH_KIND_DIRECTORY
		if xDir != yDir {
			if xDir {
				return -1
			}
			return 1
		}
		return cmp.Or(
			strings.Compare(strings.ToLower(x.GetName()), strings.ToLower(y.GetName())),
			strings.Compare(x.GetName(), y.GetName()),
		)
	})
	return out, nil
}

func pathEntry(dir string, e fs.DirEntry) (*apppb.PathEntry, bool) {
	full := filepath.Join(dir, e.Name())
	var info fs.FileInfo
	var err error
	if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		info, err = os.Stat(full)
	} else {
		info, err = e.Info()
	}
	if err != nil {
		return nil, false
	}
	var kind apppb.PathKind
	var size uint64
	switch {
	case info.IsDir():
		kind = apppb.PathKind_PATH_KIND_DIRECTORY
	case info.Mode().IsRegular():
		kind = apppb.PathKind_PATH_KIND_FILE
		size = uint64(max(info.Size(), 0))
	default:
		return nil, false
	}
	return &apppb.PathEntry{
		Name:       e.Name(),
		Path:       full,
		Kind:       kind,
		Size:       size,
		ModifiedMs: info.ModTime().UnixMilli(),
	}, true
}

// fileBlobs streams regular files previously inspected via file.read.
type fileBlobs struct{ files *pathFiles }

func (b fileBlobs) OpenBlob(ctx context.Context, peer keywire.Peer, name string, variant []byte) (state.BlobReader, bool, error) {
	if len(variant) != 0 {
		return nil, false, nil
	}
	path, ok := b.files.lookup(peer.Key, name)
	if !ok {
		return nil, false, nil
	}
	f, info, err := openRegular(path)
	if err != nil {
		return nil, false, nil
	}
	size := uint64(max(info.Size(), 0))
	digest, hashes, err := state.HashBlob(ctx, f, size, blobChunk)
	if err != nil {
		_ = f.Close()
		return nil, false, err
	}
	return newVerifiedBlob(f, size, digest, hashes), true, nil
}
