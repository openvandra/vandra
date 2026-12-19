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

func resolveCanonical(path string) string {
	clean := filepath.Clean(path)
	if r, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(r)
	}
	dir := filepath.Dir(clean)
	if dir != clean {
		if r, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(filepath.Clean(r), filepath.Base(clean))
		}
	}
	return clean
}

// isBlockedPath reports whether real (already symlink-resolved and cleaned)
// falls inside a sensitive directory or file that must never be served: the
// Node's own state and secret files, SSH/GPG/cloud keys, Vandra configuration,
// and coding agents' login credentials.
func isBlockedPath(a *App, real string) bool {
	var always []string
	add := func(p string) {
		if p != "" {
			always = append(always, resolveCanonical(p))
		}
	}
	var home, stateRoot string
	if a != nil {
		add(a.Secrets)
		add(a.CloudflareFile)
		add(a.VoiceFile)
		add(a.Browser)
		add(a.TerminalHolds)
		add(a.BridgesAddr)
		home = a.Home
		if a.StateDir != "" {
			stateRoot = resolveCanonical(a.StateDir)
		}
	}
	// The default config directory can also be the active state directory.
	// Apply its workspace exceptions below, keeping other config roots private.
	addConfig := func(dir string) {
		root := resolveCanonical(filepath.Join(dir, "vandra"))
		if root != stateRoot {
			always = append(always, root)
		}
	}
	if home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			home = h
		}
	}
	if home != "" {
		addConfig(filepath.Join(home, ".config"))
		for _, rel := range []string{
			".ssh",
			".gnupg",
			".aws",
			".netrc",
			".git-credentials",
			".claude",
			".claude.json",
			".codex",
			".pi",
			".gemini",
			".omp",
			filepath.Join(".config", "gh"),
			filepath.Join(".config", "gemini"),
			filepath.Join(".config", "omp"),
			filepath.Join(".config", "opencode"),
			filepath.Join(".local", "share", "vandra"),
			filepath.Join(".local", "state", "vandra"),
			filepath.Join(".local", "share", "opencode"),
		} {
			add(filepath.Join(home, rel))
		}
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		addConfig(cfgDir)
	}
	if dir := os.Getenv("CLAUDE_CONFIG_DIR"); dir != "" {
		add(dir)
		add(dir + ".json")
	}
	add(os.Getenv("CODEX_HOME"))
	add(os.Getenv("PI_CODING_AGENT_DIR"))
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		addConfig(xdg)
		for _, sub := range []string{"gh", "gemini", "omp", "opencode"} {
			add(filepath.Join(xdg, sub))
		}
	}
	if xdg := os.Getenv("XDG_DATA_HOME"); xdg != "" {
		for _, sub := range []string{"vandra", "opencode"} {
			add(filepath.Join(xdg, sub))
		}
	}
	if xdg := os.Getenv("XDG_STATE_HOME"); xdg != "" {
		add(filepath.Join(xdg, "vandra"))
	}
	for _, root := range always {
		if within(root, real) {
			return true
		}
	}
	if stateRoot != "" {
		if within(stateRoot, real) {
			allowed := false
			for _, okDir := range []string{a.Scratch, a.Worktrees} {
				if okDir != "" && within(resolveCanonical(okDir), real) {
					allowed = true
					break
				}
			}
			if !allowed {
				return true
			}
		}
	}
	return false
}

func resolveReadablePath(a *App, path string) (string, error) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", &state.Rejection{Code: "not_found", Message: "no file or directory at " + truncate(path, 256)}
	}
	real = filepath.Clean(real)
	if isBlockedPath(a, real) {
		return "", &state.Rejection{Code: "forbidden", Message: "path is not readable"}
	}
	return real, nil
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
	real, err := resolveReadablePath(h.app, path)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(real)
	if err != nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no file or directory at " + truncate(path, 256)}
	}
	if info.IsDir() {
		out, err := listPathDir(ctx, h.app, real, q.GetHidden(), pathReadLimits)
		if err != nil {
			return nil, err
		}
		return proto.Marshal(out)
	}
	if !info.Mode().IsRegular() {
		return nil, &state.Rejection{Code: "not_found", Message: "not a file or directory: " + truncate(path, 256)}
	}
	f, fInfo, err := openRegular(real)
	if err != nil {
		return nil, &state.Rejection{Code: "not_found", Message: "no file or directory at " + truncate(path, 256)}
	}
	ref, _ := refOf(real, f, fInfo)
	_ = f.Close()

	sniffed := sniff(real)
	var width, height uint32
	if pictures[sniffed] {
		shape := pictureSize(real)
		width = uint32(max(shape.X, 0))
		height = uint32(max(shape.Y, 0))
	}
	out := &apppb.PathInfo{
		Path:       path,
		Name:       filepath.Base(path),
		Kind:       apppb.PathKind_PATH_KIND_FILE,
		Size:       uint64(max(fInfo.Size(), 0)),
		MediaType:  shownType(real, sniffed),
		ModifiedMs: fInfo.ModTime().UnixMilli(),
		Blob:       h.files.grant(peer.Key, ref),
		Width:      width,
		Height:     height,
	}
	return proto.Marshal(out)
}

func listPathDir(ctx context.Context, a *App, path string, hidden bool, limits pathLimits) (*apppb.PathInfo, error) {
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
			entry, ok := pathEntry(a, path, e)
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

func pathEntry(a *App, dir string, e fs.DirEntry) (*apppb.PathEntry, bool) {
	full := filepath.Join(dir, e.Name())
	real, err := filepath.EvalSymlinks(full)
	if err != nil {
		return nil, false
	}
	if isBlockedPath(a, filepath.Clean(real)) {
		return nil, false
	}
	var info fs.FileInfo
	if e.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
		info, err = os.Stat(real)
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
	real, err := resolveReadablePath(b.app, h.ref.Path)
	if err != nil {
		return nil, false, err
	}
	f, info, err := openRegular(real)
	if err != nil {
		return nil, false, gone()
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
