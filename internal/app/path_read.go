package app

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	fileReadQuery      = "file.read"
	filePrefix         = "file/"
	maxFileHandles     = 256
	maxCachedHashBytes = 4 << 20
)

var (
	// maxFileBlobBytes bounds the largest file OpenBlob will hash and stream.
	maxFileBlobBytes uint64 = 256 << 20
	// hashPathBlob is state.HashBlob; tests wrap it to observe cache hits.
	hashPathBlob = state.HashBlob
)

type pathLimits struct {
	entries, scan int
}

var pathReadLimits = pathLimits{entries: 500, scan: 50_000}

type fileHandle struct {
	id     string
	peer   keywire.Key
	ref    fileRef
	hashed bool
	digest [32]byte
	hashes [][32]byte
}

// pathFiles keeps a bounded ring of handles issued by file.read so each
// opened file can be streamed as a blob under file/<id> by the peer that
// inspected it.
type pathFiles struct {
	mu          sync.Mutex
	byID        map[string]fileHandle
	order       []string
	cachedOrder []string
	cachedBytes int
}

func newPathFiles() *pathFiles {
	return &pathFiles{byID: make(map[string]fileHandle)}
}

func (p *pathFiles) grant(peer keywire.Key, ref fileRef) string {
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
		if old, ok := p.byID[evict]; ok && old.hashed {
			p.cachedBytes -= len(old.hashes) * 32
			p.dropCachedOrder(evict)
		}
		delete(p.byID, evict)
	}
	p.byID[id] = fileHandle{id: id, peer: peer, ref: ref}
	p.order = append(p.order, id)
	return filePrefix + id
}

func (p *pathFiles) lookup(peer keywire.Key, name string) (fileHandle, bool) {
	id, ok := strings.CutPrefix(name, filePrefix)
	if !ok || len(id) != 32 {
		return fileHandle{}, false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.byID[id]
	if !ok || h.peer != peer {
		return fileHandle{}, false
	}
	return h, true
}

func (p *pathFiles) cacheHashes(id string, ref fileRef, digest [32]byte, hashes [][32]byte) {
	cost := len(hashes) * 32
	if cost > maxCachedHashBytes {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	h, ok := p.byID[id]
	if !ok || h.ref != ref || h.hashed {
		return
	}
	for p.cachedBytes+cost > maxCachedHashBytes && len(p.cachedOrder) > 0 {
		evict := p.cachedOrder[0]
		p.cachedOrder = p.cachedOrder[1:]
		if old, ok := p.byID[evict]; ok && old.hashed {
			p.cachedBytes -= len(old.hashes) * 32
			old.hashed = false
			old.digest = [32]byte{}
			old.hashes = nil
			p.byID[evict] = old
		}
	}
	h.hashed = true
	h.digest = digest
	h.hashes = hashes
	p.byID[id] = h
	p.cachedOrder = append(p.cachedOrder, id)
	p.cachedBytes += cost
}

func (p *pathFiles) dropCachedOrder(id string) {
	if i := slices.Index(p.cachedOrder, id); i >= 0 {
		p.cachedOrder = slices.Delete(p.cachedOrder, i, i+1)
	}
}

func requirePermanentFilePeer(a *App, peer keywire.Peer) error {
	if peer.Role != keywire.RoleMember {
		return &state.Rejection{Code: "forbidden", Message: "only a permanent device can read files"}
	}
	if a != nil && !a.pairedForGood(peer) {
		return &state.Rejection{Code: "forbidden", Message: "only a permanent device can read files"}
	}
	return nil
}

// fileReader answers the "file.read" query.
type fileReader struct {
	app   *App
	files *pathFiles
}

func (h fileReader) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	if err := requirePermanentFilePeer(h.app, peer); err != nil {
		return nil, err
	}
	var q apppb.ReadPath
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed file.read query")
	}
	path := q.GetPath()
	if !cleanAbs(path) {
		return nil, invalid("path must be an absolute, clean path")
	}
	filter := newPathFilter(ctx, h.app)
	checked, err := resolveReadablePath(filter, path)
	if err != nil {
		return nil, err
	}
	if checked.info.IsDir() {
		out, err := listPathDir(ctx, filter, checked, q.GetHidden(), pathReadLimits)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(out)
	}
	if !checked.info.Mode().IsRegular() {
		return nil, &state.Rejection{Code: "not_found", Message: "not a file or directory: " + truncate(path, 256)}
	}
	f, fInfo, err := checked.open(ctx, filter)
	if err != nil {
		if rejectionCode(err) == "" {
			err = &state.Rejection{Code: "not_found", Message: "no file or directory at " + truncate(path, 256)}
		}
		return nil, err
	}
	defer func() { _ = f.Close() }()
	ref, stamped := refOf(path, f, fInfo)
	if !stamped {
		return nil, pathForbidden()
	}

	sniffed := sniffFile(f)
	var width, height uint32
	if pictures[sniffed] {
		shape := pictureFileSize(f)
		width = uint32(max(shape.X, 0))
		height = uint32(max(shape.Y, 0))
	}
	out := &apppb.PathInfo{
		Path:       path,
		Name:       filepath.Base(path),
		Kind:       apppb.PathKind_PATH_KIND_FILE,
		Size:       uint64(max(fInfo.Size(), 0)),
		MediaType:  shownType(checked.real, sniffed),
		ModifiedMs: fInfo.ModTime().UnixMilli(),
		Blob:       h.files.grant(peer.Key, ref),
		Width:      width,
		Height:     height,
	}
	return proto.Marshal(out)
}

func listPathDir(ctx context.Context, filter *pathFilter, checked readablePath, hidden bool, limits pathLimits) (*apppb.PathInfo, error) {
	path := checked.real
	f, err := checked.openDir(ctx, filter)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := &apppb.PathInfo{
		Path:       path,
		Name:       filepath.Base(path),
		Kind:       apppb.PathKind_PATH_KIND_DIRECTORY,
		ModifiedMs: f.info.ModTime().UnixMilli(),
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
			entry, ok := pathEntry(ctx, f, path, name)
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

func pathEntry(ctx context.Context, d openedDir, dir, name string) (*apppb.PathEntry, bool) {
	full := filepath.Join(dir, name)
	info, err := d.root.Lstat(name)
	if err != nil {
		return nil, false
	}
	if info.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		checked, err := resolveReadablePath(d.filter, full)
		if err != nil {
			return nil, false
		}
		info = checked.info
	} else if d.filter.blocked(full, info, true) {
		return nil, false
	}
	var kind apppb.PathKind
	var size uint64
	switch {
	case info.IsDir():
		kind = apppb.PathKind_PATH_KIND_DIRECTORY
	case info.Mode().IsRegular():
		// One that could not be checked is listed: it is refused, and why
		// is said, when it is read.
		if err := d.filter.checkLinks(ctx, nil, info); err != nil && !errors.Is(err, errLinksUnknown) {
			return nil, false
		}
		kind = apppb.PathKind_PATH_KIND_FILE
		size = uint64(max(info.Size(), 0))
	default:
		return nil, false
	}
	return &apppb.PathEntry{
		Name:       name,
		Path:       full,
		Kind:       kind,
		Size:       size,
		ModifiedMs: info.ModTime().UnixMilli(),
	}, true
}

// fileBlobs streams regular files previously inspected via file.read.
type fileBlobs struct {
	app   *App
	files *pathFiles
}

func (b fileBlobs) OpenBlob(ctx context.Context, peer keywire.Peer, name string, variant []byte) (state.BlobReader, bool, error) {
	if err := requirePermanentFilePeer(b.app, peer); err != nil {
		return nil, false, err
	}
	if len(variant) != 0 {
		return nil, false, nil
	}
	h, ok := b.files.lookup(peer.Key, name)
	if !ok {
		return nil, false, nil
	}
	_, f, info, err := b.app.openReadable(ctx, h.ref.Path)
	if err != nil {
		if rejectionCode(err) == "" {
			err = gone()
		}
		return nil, false, err
	}
	if !h.ref.is(f, info) {
		_ = f.Close()
		return nil, false, gone()
	}
	size := uint64(max(info.Size(), 0))
	if size > maxFileBlobBytes {
		_ = f.Close()
		return nil, false, &state.Rejection{Code: "too_large", Message: "file exceeds the maximum streamable size"}
	}
	if h.hashed {
		return newVerifiedBlob(f, size, h.digest, h.hashes), true, nil
	}
	digest, hashes, err := hashPathBlob(ctx, f, size, blobChunk)
	if err != nil {
		_ = f.Close()
		return nil, false, err
	}
	if after, err := f.Stat(); err != nil || !h.ref.is(f, after) {
		_ = f.Close()
		return nil, false, gone()
	}
	b.files.cacheHashes(h.id, h.ref, digest, hashes)
	return newVerifiedBlob(f, size, digest, hashes), true, nil
}
