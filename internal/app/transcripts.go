package app

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// maxIndexed bounds how many transcripts are indexed at once.
	maxIndexed = 256
	// maxLine bounds one transcript line; longer lines yield no items.
	maxLine = 64 << 20
	// readBuffer is how much of a transcript is read at once: lines with
	// images run to megabytes, and small reads made indexing a large
	// transcript mostly system calls.
	readBuffer = 256 << 10
	// markItems and markBytes bound how far a read projects lines before
	// the item it starts at: a mark is set at an item that many items or
	// bytes after the last.
	markItems = 64
	markBytes = 1 << 20
	// chunkLines bounds the lines a read projects together: a page needs
	// few.
	chunkLines = 128
	// maxFresh bounds the ids of items indexed kept to be handed out, the
	// latest.
	maxFresh = 4096
	// slowRead is how long a transcript's read or wait for one takes
	// before the log says so.
	slowRead = time.Second
)

// transcripts serves transcript logs by projecting the agent's own files.
// It keeps only an index from log offset to file position, and projects
// lines again on each read, so the agent's file stays the only copy.
type transcripts struct {
	lookup func(ctx context.Context, id string) (SessionRef, Agent, bool, error)
	// prices are those a request's usage is priced at as it is read.
	prices func() *prices.Prices
	// book, if set, says how each provider is priced now.
	book func() *priceBook
	// turns, if set, takes up into l the turns this Node ran of a session,
	// which say at whose prices the usage within them is priced.
	turns func(ctx context.Context, session string, l *nodeTurnLog) error
	// cache keeps the indexes across restarts; nil, or returning nil,
	// keeps them in memory only.
	cache func() TranscriptIndex

	// follower watches the agent's file of each transcript indexed.
	follower *follower
	// tasksChanged, if set, hears that a transcript's background tasks
	// changed, or that it named its session anew; it must not block.
	tasksChanged func()
	// loadStarted, if set, hears that a refresh has lines to read; it must
	// not block.
	loadStarted func()
	// ready, if set, hears that an index became whole and ready to scan;
	// it must not block.
	ready func()

	mu      sync.Mutex
	indexes map[string]*index
	clock   uint64
	// generation invalidates lookups made outside mu. A global counter
	// leaves no per-session state behind when an index is forgotten.
	generation uint64
}

// index locates the items of one transcript: its copied parts, then the
// agent's file. Files only grow; one that shrinks was rewritten and starts
// a new epoch. It keeps a mark every so many items and what each usage
// item's request used, in the cache as they are indexed: a read starts
// projecting lines at the mark before it.
type index struct {
	mu sync.Mutex
	// source is what the session read was looked up as (sourceOf).
	source string
	// turns are those this Node ran of the session, guarded by turnsMu.
	turnsMu sync.Mutex
	turns   nodeTurnLog
	agent   Agent
	segs    []segment
	// desc names the files and parts, for the epoch; key names them in
	// the cache.
	desc  []byte
	key   string
	cache TranscriptIndex
	// loaded marks that what the cache kept has been looked for, and
	// takenUp that it was taken up, until the refresh that did so ends:
	// only what grew while the Node did not watch is shown from a tail
	// found again.
	loaded, takenUp bool
	// During a cache upgrade keep the verified origin and probes until
	// every segment has been metered again, even across chunk saves.
	replay      *TranscriptHead
	interrupted bool
	epoch       []byte
	// begun marks that the first line has been read and the epoch derived
	// from it.
	begun bool
	// chained marks an epoch derived from a rewrite rather than from the
	// first line.
	chained bool
	// items counts the items indexed, saved those the cache keeps.
	items, saved int
	// dirty marks lines indexed since the cache last kept the index, and
	// unsaved counts their bytes.
	dirty   bool
	unsaved int64
	// marks are those of the items the cache does not keep, in order;
	// last is the latest mark, if marked.
	marks  []TranscriptMark
	last   TranscriptMark
	marked bool
	// fresh are the ids of the latest items indexed since refresh last
	// handed them out: a read indexes lines too, and those must still
	// reach the transcript's followers.
	fresh []string
	used  uint64
	// meter reads the lines as they are indexed, for which model each
	// request asked: an agent may say so only in an earlier line. nil for
	// an agent that is not Metered.
	meter Meter
	// usage is what each usage item's request used, by the item's offset,
	// of the items the cache does not keep.
	usage map[int]Usage
	// tasks follows the background tasks as lines are indexed; background
	// is what it last had running, read without the index's lock.
	tasks      taskTracker
	background atomic.Pointer[[]*apppb.BackgroundTask]
	// titled marks a title indexed since takeTasks last told of news.
	titled bool
	// agentTitle survives publication so a cached index can offer it after restart.
	agentTitle string
	// subagents is what it last had of the subagents, for an agent that
	// is Delegating, read without the index's lock.
	subagents atomic.Pointer[[]*apppb.Subagent]
	// title is the latest title the agent named the session with, as
	// lines were indexed, not yet taken by the session; read without the
	// index's lock.
	title  atomic.Pointer[string]
	notify func()
	// reading is how far the refresh running has read, nil between
	// refreshes, read without the index's lock.
	reading atomic.Pointer[loadProgress]
	// started hears that a refresh has lines to read; ready that the index
	// became whole and ready to scan.
	started func()
	ready   func()
	// lastUser is the offset of the last user message indexed, if anyUser,
	// since the index was taken up or begun again.
	lastUser int
	anyUser  bool
	// tailed marks a transcript shown from its tail first, its offsets
	// counting from cut, the byte of its agent's file the tail starts at
	// (see transcript_tail.go). base is the offset of its first item,
	// once based; an index not tailed is based at 0.
	tailed bool
	cut    int64
	base   uint64
	based  bool
	// prev is the epoch the index stood under before its tail was found
	// again, past what it had indexed, with its first item at prevBase:
	// the items it had keep their order, at offsets shifted once the
	// start is known (see regrow).
	prev     []byte
	prevBase uint64
	// tail serves the end of the transcript while it is indexed behind,
	// indexing, and back what lies before the cut, read back on demand
	// (see transcript_back.go); both nil once the index has caught up.
	back *back
	// tail serves the end of the transcript while it is indexed behind,
	// indexing; nil once the index has caught up. caught is closed once
	// the indexing behind ends, as it does when behind says it failed.
	tail     *tail
	indexing bool
	caught   chan struct{}
	behind   error
	// gen counts the index's beginnings again, which stop indexing behind.
	gen int
}

// lock takes x's lock for op and returns its release. A wait for it, or a
// hold of it, of slowRead or more is logged with op.
func (x *index) lock(op string) func() {
	asked := time.Now()
	x.mu.Lock()
	got := time.Now()
	if waited := got.Sub(asked); waited >= slowRead {
		slog.Info("a transcript waited for its lock", "file", filepath.Base(x.growing()), "op", op, "waited", waited.Round(time.Millisecond))
	}
	return func() {
		if held := time.Since(got); held >= slowRead {
			slog.Info("a transcript's lock was held long", "file", filepath.Base(x.growing()), "op", op, "held", held.Round(time.Millisecond))
		}
		x.mu.Unlock()
	}
}

// segment is one file of a transcript. A copied part ends at limit; the
// agent's file has limit -1 and grows.
type segment struct {
	path  string
	limit int64
	size  int64 // bytes indexed, ending after a newline
	full  bool  // a copied part, wholly indexed
	// probe tells the first probed bytes from others.
	probe  []byte
	probed int64
}

func newIndex(agent Agent, t Transcript, cache TranscriptIndex) *index {
	x := &index{agent: agent, cache: cache, usage: map[int]Usage{}, based: true}
	x.tasks.changed = true // kept for readers once first indexed, if none run
	x.newMeter()
	for _, p := range t.Copied[:min(len(t.Copied), maxCopied)] {
		x.segs = append(x.segs, segment{path: p.Path, limit: p.Size})
	}
	x.segs = append(x.segs, segment{path: t.Path, limit: -1})
	for _, s := range x.segs {
		x.desc = fmt.Appendf(x.desc, "%s\x00%d\x00", s.path, s.limit)
	}
	sum := sha256.Sum256(x.desc)
	x.key = hex.EncodeToString(sum[:16])
	return x
}

func newTranscripts(lookup func(context.Context, string) (SessionRef, Agent, bool, error), prices func() *prices.Prices, f *follower) *transcripts {
	return &transcripts{lookup: lookup, prices: prices, follower: f, indexes: map[string]*index{}}
}

// growing is the agent's own file of the transcript, the one that grows.
func (x *index) growing() string { return x.segs[len(x.segs)-1].path }

func (x *index) newMeter() {
	x.meter = nil
	if m, ok := as[Metered](x.agent); ok {
		x.meter = m.Meter()
	}
}

// index returns session's index, or nil if there is no such session.
func (t *transcripts) index(ctx context.Context, session string) (*index, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		t.mu.Lock()
		generation := t.generation
		x := t.indexes[session]
		t.clock++
		if x != nil {
			x.used = t.clock
		}
		t.mu.Unlock()
		if x != nil {
			return x, nil
		}
		r, agent, ok, err := t.lookup(ctx, session)
		if err != nil || !ok {
			return nil, err
		}
		var cache TranscriptIndex
		if t.cache != nil {
			cache = t.cache()
		}
		t.mu.Lock()
		if generation != t.generation {
			// A move or drop may have overtaken lookup, even with no
			// cached index to drop. Look up the committed source again.
			t.mu.Unlock()
			continue
		}
		if x = t.indexes[session]; x == nil {
			source := sessionTranscript(agent, r)
			if source.Unavailable {
				t.mu.Unlock()
				return nil, errors.New("agent transcript unavailable")
			}
			if len(t.indexes) >= maxIndexed {
				t.evictLocked()
			}
			x = newIndex(agent, source, cache)
			x.source = sourceOf(r)
			x.notify = t.tasksChanged
			x.started = t.loadStarted
			x.ready = t.ready
			t.indexes[session] = x
			t.follower.want(session, x.growing())
		}
		x.used = t.clock
		t.mu.Unlock()
		return x, nil
	}
}

// warm indexes session's transcript ahead of its first read, as a read
// would.
func (t *transcripts) warm(ctx context.Context, session string) error {
	x, err := t.index(ctx, session)
	if err != nil || x == nil {
		return err
	}
	defer x.lock("warm")()
	return x.refresh(ctx)
}

// moved drops session's index if the session is now looked up as another
// source, as after it was taken back: an index made from what it was
// before, even while it changed, is read no more.
func (t *transcripts) moved(session, source string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if x := t.indexes[session]; x == nil || x.source != source {
		t.dropLocked(session)
	}
}

// sourceOf is what names the transcript a reader of r reads: the agent's
// session it shows, any prior handoff chain, and for a new one, how often
// it was taken back.
func sourceOf(r SessionRef) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\x00%d", r.Native, r.Rewinds)
	for _, p := range r.PriorNatives {
		fmt.Fprintf(&b, "\x00%s:%d", p.Native, p.Size)
	}
	return b.String()
}

// sessionTranscript resolves r's transcript and prepends any read-only prior
// native segments left behind by earlier provider handoffs, oldest first,
// without duplicating segments or exceeding maxCopied.
func sessionTranscript(agent Agent, r SessionRef) Transcript {
	cur := agent.Transcript(r)
	if cur.Unavailable || len(r.PriorNatives) == 0 {
		return cur
	}
	var copied []Part
	seen := map[string]struct{}{}
	add := func(p Part) {
		if p.Path == "" || p.Size <= 0 {
			return
		}
		key := fmt.Sprintf("%s\x00%d", p.Path, p.Size)
		if _, dup := seen[key]; dup {
			return
		}
		seen[key] = struct{}{}
		copied = append(copied, p)
	}
	for _, prior := range r.PriorNatives {
		if prior.Native == "" || prior.Native == r.Native {
			continue
		}
		pr := r
		pr.Native, pr.ForkFrom, pr.ForkAt, pr.PriorNatives = prior.Native, "", "", nil
		pt := agent.Transcript(pr)
		if pt.Unavailable {
			continue
		}
		for _, cp := range pt.Copied {
			add(cp)
		}
		if pt.Path != "" && pt.Path != cur.Path {
			add(Part{Path: pt.Path, Size: prior.Size})
		}
	}
	for _, cp := range cur.Copied {
		add(cp)
	}
	if len(copied) > maxCopied {
		copied = copied[len(copied)-maxCopied:]
	}
	cur.Copied = copied
	return cur
}

// forget drops session's index, so the next read looks the session up
// again.
func (t *transcripts) forget(session string) {
	t.mu.Lock()
	t.dropLocked(session)
	t.mu.Unlock()
}

func (t *transcripts) dropLocked(session string) {
	t.generation++
	if x := t.indexes[session]; x != nil {
		t.follower.drop(session, x.growing())
		delete(t.indexes, session)
	}
}

// forgetAgent drops the indexes read through agent, a generation taken
// out of use: the next read of each looks its session up again, through
// the generation in use then, rather than reading through one stopped.
func (t *transcripts) forgetAgent(agent Agent) {
	if agent == nil || !reflect.TypeOf(agent).Comparable() {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for s, x := range t.indexes {
		if x.agent == agent {
			t.dropLocked(s)
		}
	}
}

func (t *transcripts) evictLocked() {
	var oldest string
	for s, x := range t.indexes {
		if oldest == "" || x.used < t.indexes[oldest].used {
			oldest = s
		}
	}
	t.dropLocked(oldest)
}

// refresh indexes lines appended to session's transcript and returns the
// ids of the items indexed since the last call, by it or by a read: of
// many, the latest maxFresh.
func (t *transcripts) refresh(ctx context.Context, session string) ([]string, error) {
	x, err := t.index(ctx, session)
	if err != nil || x == nil {
		return nil, err
	}
	defer x.lock("refresh")()
	err = x.refresh(ctx)
	ids := x.fresh
	x.fresh = nil
	return ids, err
}

// head returns where session's transcript stands as last indexed: its
// epoch and the offset after its last item.
func (t *transcripts) head(session string) ([]byte, uint64) {
	epoch, head, _ := t.turnHead(session)
	return epoch, head
}

// turnHead also snapshots the growing segment. Some native events have
// no projected items, so item offsets cannot delimit them.
func (t *transcripts) turnHead(session string) ([]byte, uint64, LineRange) {
	t.mu.Lock()
	x := t.indexes[session]
	t.mu.Unlock()
	if x == nil {
		return nil, 0, LineRange{}
	}
	defer x.lock("head")()
	if x.interrupted {
		return nil, 0, LineRange{}
	}
	return x.epoch, x.head(), LineRange{Path: x.growing(), To: x.end(len(x.segs) - 1)}
}

// openIndex returns or opens the transcript index for session without querying
// the store. Returns nil when agent is nil or the transcript is unavailable.
func (t *transcripts) openIndex(session string, r SessionRef, agent Agent) *index {
	if agent == nil {
		return nil
	}
	src := sourceOf(r)
	t.mu.Lock()
	x := t.indexes[session]
	if x != nil && x.source != src {
		t.dropLocked(session)
		x = nil
	}
	if x != nil {
		t.clock++
		x.used = t.clock
	}
	t.mu.Unlock()
	if x != nil {
		return x
	}
	var cache TranscriptIndex
	if t.cache != nil {
		cache = t.cache()
	}
	t.mu.Lock()
	x = t.indexes[session]
	if x != nil && x.source != src {
		t.dropLocked(session)
		x = nil
	}
	if x == nil {
		source := sessionTranscript(agent, r)
		if source.Unavailable {
			t.mu.Unlock()
			return nil
		}
		if len(t.indexes) >= maxIndexed {
			t.evictLocked()
		}
		x = newIndex(agent, source, cache)
		x.source = src
		x.notify = t.tasksChanged
		x.started = t.loadStarted
		x.ready = t.ready
		t.indexes[session] = x
		t.follower.want(session, x.growing())
	}
	t.clock++
	x.used = t.clock
	t.mu.Unlock()
	return x
}

// refreshedHead refreshes session's transcript from disk without querying the
// store and reports its current epoch and head offset.
func (t *transcripts) refreshedHead(ctx context.Context, session string, r SessionRef, agent Agent) (epoch []byte, head uint64, ok bool, err error) {
	x := t.openIndex(session, r, agent)
	if x == nil {
		return nil, 0, false, nil
	}
	defer x.lock("refreshedHead")()
	if err := x.refresh(ctx); err != nil {
		return nil, 0, false, err
	}
	if x.interrupted {
		return nil, 0, false, nil
	}
	return x.epoch, x.head(), true, nil
}

// deleteCutPoint refreshes session's transcript from disk without querying the
// store, returning its current epoch and head offset along with the exact item
// id immediately preceding targetStart (empty when targetStart is 0) so a
// guarded failed-turn delete cannot discard earlier transcript content.
func (t *transcripts) deleteCutPoint(ctx context.Context, session string, r SessionRef, agent Agent, targetEpoch []byte, targetStart uint64) (epoch []byte, head uint64, expectedAt string, cutOK bool, err error) {
	x := t.openIndex(session, r, agent)
	if x == nil {
		return nil, 0, "", false, nil
	}
	defer x.lock("deleteCut")()
	if err := x.refresh(ctx); err != nil {
		return nil, 0, "", false, err
	}
	if x.interrupted {
		return nil, 0, "", false, nil
	}
	epoch, head = x.epoch, x.head()
	if len(epoch) == 0 || !bytes.Equal(epoch, targetEpoch) || targetStart > head {
		return epoch, head, "", false, nil
	}
	if targetStart == 0 {
		return epoch, head, "", true, nil
	}
	if targetStart <= x.start() {
		return epoch, head, "", false, nil
	}
	lo := targetStart - 1
	if x.back != nil && lo < x.cutOffset() && (!x.based || lo >= x.base+uint64(x.items)) {
		if err := x.readBack(lo, math.MaxInt64); err != nil {
			return epoch, head, "", false, err
		}
	}
	lines, first, err := x.readsFrom(lo)
	if err != nil {
		return epoch, head, "", false, err
	}
	var prev *apppb.Item
	for i := first; i < targetStart; {
		if err := ctx.Err(); err != nil {
			return epoch, head, "", false, err
		}
		got, err := lines.next()
		if err != nil {
			return epoch, head, "", false, err
		}
		if len(got) == 0 {
			break
		}
		for _, line := range got {
			for _, it := range line.Items {
				if i >= targetStart {
					break
				}
				if i == lo {
					prev = it
				}
				i++
			}
		}
	}
	// Only accept the immediately preceding item when it is a recorded agent
	// item with an id; cutting at an earlier agent item would discard trailing
	// tool calls, results, or other items from the preceding turn.
	if prev != nil && prev.GetAgent() != nil && prev.GetId() != "" {
		return epoch, head, prev.GetId(), true, nil
	}
	return epoch, head, "", false, nil
}

// transcriptHead is where a transcript stands: its epoch, the offset of
// its first item and the offset after its last. Its items under prev, the
// epoch before its tail was found again, stand shift further on.
type transcriptHead struct {
	index        *index
	epoch        []byte
	start, items uint64
	prev         []byte
	shift        uint64
}

func (x *index) isReady() bool { return !x.interrupted && x.epoch != nil && x.tail == nil && x.based }

// heads returns where each indexed transcript stands, of those indexed
// whole since taken up.
func (t *transcripts) heads() map[string]transcriptHead {
	t.mu.Lock()
	indexes := make(map[string]*index, len(t.indexes))
	for id, x := range t.indexes {
		indexes[id] = x
	}
	t.mu.Unlock()
	out := make(map[string]transcriptHead, len(indexes))
	for id, x := range indexes {
		if h, ok := x.scanHead(); ok {
			out[id] = h
		}
	}
	return out
}

func (x *index) scanHead() (transcriptHead, bool) {
	defer x.lock("heads")()
	if !x.isReady() {
		return transcriptHead{}, false
	}
	h := transcriptHead{index: x, epoch: x.epoch, start: x.base, items: x.head()}
	if x.prev != nil {
		h.prev, h.shift = x.prev, x.base-x.prevBase
	}
	return h, true
}

// epoch16 is a store epoch as state carries it, from the Node's own
// 16-byte representation.
func epoch16(b []byte) (e [16]byte) {
	copy(e[:], b)
	return e
}

// ReadLog serves transcript/ logs to this Node's own devices and owner
// Nodes alike; the log is the same for every peer, so it ignores it. A
// transcript shown from its tail is served from it while it is indexed.
func (t *transcripts) ReadLog(ctx context.Context, _ keywire.Peer, log string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	return t.read(ctx, log, from, limit, maxBytes, false, t.snapshot())
}

// readLog reads a transcript's log as ReadLog does, once it is indexed
// whole: what the Node reads of a log itself, for turns and usage, counts
// on all of it.
func (t *transcripts) readLog(ctx context.Context, log string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	return t.read(ctx, log, from, limit, maxBytes, true, t.snapshot())
}

func (t *transcripts) read(ctx context.Context, log string, from uint64, limit, maxBytes int, whole bool, prices priceSnapshot) (state.LogPage, error) {
	if err := ctx.Err(); err != nil {
		return state.LogPage{}, err
	}
	session := strings.TrimPrefix(log, transcriptPrefix)
	if !validID(session) {
		return state.LogPage{Epoch: epoch16([]byte{0})}, nil
	}
	x, err := t.index(ctx, session)
	if err != nil {
		return state.LogPage{}, err
	}
	if x == nil {
		return state.LogPage{Epoch: epoch16([]byte{0})}, nil
	}
	if t.turns != nil {
		x.turnsMu.Lock()
		err := t.turns(ctx, session, &x.turns)
		x.turnsMu.Unlock()
		if err != nil {
			return state.LogPage{}, err
		}
	}
	for {
		unlock := x.lock("read")
		if err := x.refresh(ctx); err != nil {
			unlock()
			return state.LogPage{}, err
		}
		if !whole || x.tail == nil {
			defer unlock()
			return t.page(ctx, x, session, from, limit, maxBytes, prices)
		}
		caught := x.caught
		unlock()
		select {
		case <-caught:
		case <-ctx.Done():
			return state.LogPage{}, context.Cause(ctx)
		}
		unlock = x.lock("read")
		behind := x.behind
		if x.tail == nil {
			behind = nil
		}
		unlock()
		if behind != nil {
			return state.LogPage{}, behind
		}
	}
}

// page reads x's items from offset from, reading back to it first where
// the index has yet to reach it.
func (t *transcripts) page(ctx context.Context, x *index, session string, from uint64, limit, maxBytes int, prices priceSnapshot) (state.LogPage, error) {
	if x.back != nil && from < x.cutOffset() && (!x.based || from >= x.base+uint64(x.items)) {
		// Short of the start known, a read near what was read back reads
		// back to it within a bound, and one further, as a subscription's
		// first from 0, sees the start above it; past the start, all is
		// read back to where the index stands.
		limit := int64(backRead)
		if x.based {
			limit = math.MaxInt64
		} else if x.backStart()-min(from, x.backStart()) > backReach {
			limit = 0
		}
		if err := x.readBack(from, limit); err != nil {
			return state.LogPage{}, err
		}
	}
	page := state.LogPage{Epoch: epoch16(x.epoch), Start: x.start(), Head: x.head()}
	if from < page.Start || from >= page.Head {
		return page, nil
	}
	lines, first, err := x.readsFrom(from)
	if err != nil {
		return page, err
	}
	used := usageReader{x: x}
	// turns are read at the first usage item.
	var turns []nodeTurn
	turnsRead := false
	size := 0
	for i := first; i < page.Head; {
		if err := ctx.Err(); err != nil {
			return state.LogPage{}, err
		}
		got, err := lines.next()
		if err != nil {
			return page, err
		}
		for _, line := range got {
			first := i // the offset of the line's first item
			blob := func(k, n int) string { return imageBlob(session, x.epoch, first+uint64(k), n) }
			for _, it := range shown(line.Items, blob) {
				if i < from {
					i++
					continue
				}
				x.tasks.name(it)
				if it.GetUsage() != nil {
					u, ok, err := x.usageAt(&used, i, it.GetId(), line.Used)
					if err != nil {
						return page, err
					}
					if ok {
						if !turnsRead {
							x.turnsMu.Lock()
							turns, turnsRead = x.turns.under(x.epoch), true
							x.turnsMu.Unlock()
						}
						book := prices.book
						priceUsage(it.GetUsage(), u, prices.catalog, book.request(book.priceAt(turns, i), u))
					}
				}
				b, err := proto.Marshal(it)
				if err != nil {
					return page, err
				}
				if len(page.Entries) == limit || (len(page.Entries) > 0 && size+len(b) > maxBytes) {
					return page, nil
				}
				page.Entries = append(page.Entries, b)
				size += len(b)
				i++
			}
		}
	}
	return page, nil
}

// readsFrom reads the lines from the one holding the item at offset o,
// which lies within [start, head), and returns the offset of its first
// item: from the index where it has read so far, else from the tail, else
// from what was read back.
func (x *index) readsFrom(o uint64) (*lineReads, uint64, error) {
	var m Meter
	if lw, ok := as[Linewise](x.agent); ok && x.back != nil {
		m = lw.Meter()
	}
	c := x.cutOffset()
	switch {
	case x.based && o < x.base+uint64(x.items):
		k, err := x.mark(int(o - x.base))
		r := x.reads(k)
		r.meter = m
		return r, x.base + uint64(k.Item-k.K), err
	case o >= c:
		t := x.tail
		i := t.line(int(o - c))
		return &lineReads{x: x, seg: len(x.segs) - 1, pos: t.starts[i], meter: m}, c + uint64(t.firsts[i]), nil
	}
	k := x.backMark(o)
	return &lineReads{x: x, seg: k.seg, pos: k.pos, meter: m}, c - uint64(k.after), nil
}

// usageAt is what the request of the usage item id at offset o used, its
// line's requests used: as the index or the tail metered them in order;
// read back, as metered with the line, which only a Linewise agent's
// lines are.
func (x *index) usageAt(r *usageReader, o uint64, id string, used []Usage) (Usage, bool, error) {
	switch c := x.cutOffset(); {
	case x.based && o < x.base+uint64(x.items):
		return r.at(int(o - x.base))
	case o >= c:
		u, ok := x.tail.usage[int(o-c)]
		return u, ok, nil
	}
	for _, u := range used {
		if "usage:"+u.ID == id {
			return u, true, nil
		}
	}
	return Usage{}, false, nil
}

// mark returns the last mark at or before item.
func (x *index) mark(item int) (TranscriptMark, error) {
	i, found := slices.BinarySearchFunc(x.marks, item, func(m TranscriptMark, item int) int { return m.Item - item })
	switch {
	case found:
		return x.marks[i], nil
	case i > 0:
		return x.marks[i-1], nil
	case x.saved == 0:
		return TranscriptMark{}, nil
	}
	m, _, err := x.cache.Mark(x.key, item)
	return m, err
}

// refresh indexes lines appended since the last call. Each copied part is
// indexed whole before the next segment.
func (x *index) refresh(ctx context.Context) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	wasReady := x.isReady()
	defer func() {
		x.interrupted = err != nil
		if !wasReady && x.isReady() && x.ready != nil {
			x.ready()
		}
	}()
	// Replay verified files in order, without choosing a new offset origin
	// or loading an arbitrarily grown suffix from an old cut into memory.
	if !x.loaded {
		x.load()
	}
	defer func() { x.takenUp = false }()
	if x.tail != nil {
		return x.refreshTail(ctx)
	}
	var total int64
	shrunk := false
	for i := range x.segs {
		s := &x.segs[i]
		if s.full {
			total += s.size
			continue
		}
		st, err := os.Stat(s.path)
		if err != nil {
			continue
		}
		end := st.Size()
		if s.limit >= 0 {
			end = min(end, s.limit)
		}
		total += end
		shrunk = shrunk || st.Size() < s.size
	}
	if shrunk {
		x.rewritten()
	}
	// A first opening with much to read, or one cut short, shows the
	// tail; so does one that has much more to read than it had indexed.
	if read := x.indexed(); x.replay == nil && total-read >= tailFirst {
		if st, err := os.Stat(x.growing()); err == nil {
			shown := false
			switch {
			case read == 0 && !x.tailed || x.tailed && !x.based:
				shown, err = x.beginTail(st.Size())
			case x.takenUp:
				shown, err = x.regrow(st.Size())
			}
			if shown || err != nil {
				return err
			}
		}
	}
	if read := x.indexed(); read < total {
		begun := time.Now()
		x.reading.Store(&loadProgress{since: begun, read: read, total: total})
		defer x.reading.Store(nil)
		defer func() {
			if took := time.Since(begun); took >= slowRead {
				slog.Info("a transcript was read slowly", "file", filepath.Base(x.growing()), "bytes", x.indexed()-read, "took", took.Round(time.Millisecond))
			}
		}()
		if x.started != nil {
			x.started()
		}
	}
	for i := range x.segs {
		done, err := x.refreshSeg(ctx, i, -1, -1)
		if err != nil || !done {
			return err
		}
	}
	if x.epoch == nil {
		x.epoch, x.dirty = epochOf(x.desc, nil, nil), true
	}
	if x.replay != nil {
		x.replay, x.dirty = nil, true
	}
	x.takeTasks()
	x.save()
	return nil
}

// indexed is the bytes of the transcript's files indexed.
func (x *index) indexed() (n int64) {
	for _, s := range x.segs {
		n += s.size
	}
	return n
}

// rewritten starts the index again under a new epoch, chained from the
// last.
func (x *index) rewritten() {
	x.replay = nil
	x.epoch, x.begun, x.chained = epochOf(x.desc, nil, x.epoch), false, true
	x.items, x.saved, x.dirty, x.unsaved = 0, 0, true, 0
	x.marks, x.last, x.marked, x.fresh = nil, TranscriptMark{}, false, nil
	clear(x.usage)
	x.newMeter()
	_ = x.tasks.resume(nil)
	x.lastUser, x.anyUser = 0, false
	x.agentTitle = ""
	x.title.Store(nil)
	for i := range x.segs {
		x.segs[i].size, x.segs[i].full = 0, false
	}
	x.tailed, x.cut, x.base, x.based, x.prev, x.prevBase = false, 0, 0, true, nil, 0
	if x.caught != nil && x.indexing {
		close(x.caught)
	}
	x.tail, x.back, x.indexing, x.caught, x.behind = nil, nil, false, nil, nil
	x.reading.Store(nil)
	x.gen++
}

// userSince says whether a user message was indexed at or after offset
// start under epoch, or at all for start 0, as a first turn starts before
// its transcript has an epoch; as far as the index has read since it was
// taken up.
func (t *transcripts) userSince(session string, epoch []byte, start uint64) bool {
	t.mu.Lock()
	x := t.indexes[session]
	t.mu.Unlock()
	if x == nil {
		return false
	}
	defer x.lock("userSince")()
	last, any := uint64(x.base)+uint64(x.lastUser), x.anyUser && x.based
	if x.tail != nil && x.tail.anyUser {
		last, any = x.cutOffset()+uint64(x.tail.lastUser), true
	}
	return any && (start == 0 || bytes.Equal(x.epoch, epoch)) && last >= start
}

// takeTasks keeps what the tracker has running for readers, if it
// changed, and tells of it, as of a title newly indexed.
func (x *index) takeTasks() {
	titled := x.titled
	x.titled = false
	if !x.tasks.changed {
		if titled && x.notify != nil {
			x.notify()
		}
		return
	}
	x.tasks.changed = false
	run := x.tasks.running()
	x.background.Store(&run)
	if _, ok := as[Delegating](x.agent); ok {
		subs := x.tasks.subagents()
		x.subagents.Store(&subs)
	}
	if x.notify != nil {
		x.notify()
	}
}

// titles is the titles the agents named sessions with in their
// transcripts, as last indexed, that the sessions have not taken.
func (t *transcripts) titles() map[string]*string {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]*string{}
	for s, x := range t.indexes {
		if p := x.title.Load(); p != nil {
			out[s] = p
		}
	}
	return out
}

// tookTitle marks title p as taken by session, unless a later one was
// indexed since.
func (t *transcripts) tookTitle(session string, p *string) {
	t.mu.Lock()
	x := t.indexes[session]
	t.mu.Unlock()
	if x != nil {
		x.title.CompareAndSwap(p, nil)
	}
}

// background is each indexed transcript's background tasks still running,
// as far as it says, by session; those with none are left out.
func (t *transcripts) background() map[string][]*apppb.BackgroundTask {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string][]*apppb.BackgroundTask{}
	for s, x := range t.indexes {
		if run := x.background.Load(); run != nil && len(*run) > 0 {
			out[s] = *run
		}
	}
	return out
}

// subagents is each indexed transcript's subagents, by session, as the
// latest snapshot of them: one taken again is the same pointer. Those with
// none are left out.
func (t *transcripts) subagents() map[string]*[]*apppb.Subagent {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]*[]*apppb.Subagent{}
	for s, x := range t.indexes {
		if subs := x.subagents.Load(); subs != nil && len(*subs) > 0 {
			out[s] = subs
		}
	}
	return out
}

// indexed says whether session's transcript is indexed, so that what
// background has of it is all there is.
// tasks is session's background tasks and subagents as its transcript was
// last read; indexed says it has been.
func (t *transcripts) tasks(session string) (tasks []*apppb.BackgroundTask, subs []*apppb.Subagent, indexed bool) {
	t.mu.Lock()
	x := t.indexes[session]
	t.mu.Unlock()
	if x == nil {
		return nil, nil, false
	}
	run := x.background.Load()
	if run == nil {
		return nil, nil, false
	}
	if s := x.subagents.Load(); s != nil {
		subs = *s
	}
	return *run, subs, true
}

// taskSnapshot tells one reading of a transcript's background tasks and
// subagents from another: what is learned anew is another pointer.
type taskSnapshot struct {
	tasks *[]*apppb.BackgroundTask
	subs  *[]*apppb.Subagent
}

func (x *index) taskSnapshot() taskSnapshot {
	return taskSnapshot{x.background.Load(), x.subagents.Load()}
}

// taskSnapshot is session's as last read, empty if it has not been.
func (t *transcripts) taskSnapshot(session string) taskSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	if x := t.indexes[session]; x != nil {
		return x.taskSnapshot()
	}
	return taskSnapshot{}
}

func (t *transcripts) taskSnapshots() map[string]taskSnapshot {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make(map[string]taskSnapshot, len(t.indexes))
	for id, x := range t.indexes {
		out[id] = x.taskSnapshot()
	}
	return out
}

func (t *transcripts) indexed(session string) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	x := t.indexes[session]
	return x != nil && x.background.Load() != nil
}

// refreshSeg indexes segment i's new lines, up to byte to of it if to is
// not negative, and reports whether later segments may follow: the
// agent's file always may, being last, and a copied part once wholly
// read. A copied part whose file is gone is empty. With gen negative, the
// caller holds the index's lock; else the lines are indexed under it a
// chunk at a time, as the index behind a tail is, until gen ends.
func (x *index) refreshSeg(ctx context.Context, i int, to int64, gen int) (bool, error) {
	hold := func() (func(), error) {
		if gen < 0 {
			return func() {}, nil
		}
		unlock := x.lock("index behind")
		if x.gen != gen {
			unlock()
			return nil, errRestarted
		}
		return unlock, nil
	}
	unlock, err := hold()
	if err != nil {
		return false, err
	}
	s := &x.segs[i]
	x.reachCut(i)
	path, limit, full, from, meter := s.path, s.limit, s.full, s.size, x.meter
	unlock()
	if full {
		return true, nil
	}
	st, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		unlock, err := hold()
		if err != nil {
			return false, err
		}
		s.full = limit >= 0
		x.dirty = x.dirty || s.full
		unlock()
		return true, nil
	}
	if err != nil {
		return false, err
	}
	end := st.Size()
	if limit >= 0 {
		end = min(end, limit)
	}
	if to >= 0 {
		end = min(end, to)
	}
	// Lines are read, metered in order, and projected all at once, streamed
	// so that the agent reads on while they are indexed. An unfinished last
	// line is indexed once it ends.
	err = streamRange(ctx, x.agent, LineRange{Path: path, From: from, To: end}, true, meter, func(got []LineRead) error {
		unlock, err := hold()
		if err != nil {
			return err
		}
		defer unlock()
		return x.indexLines(i, got)
	})
	if err != nil {
		return false, err
	}
	if limit >= 0 {
		// Copied parts end after a newline; whatever is short of the limit
		// will not come.
		unlock, err := hold()
		if err != nil {
			return false, err
		}
		s.full, x.dirty = true, true
		unlock()
	}
	return true, nil
}

// indexLines indexes lines read from where segment i's indexed bytes end.
func (x *index) indexLines(i int, got []LineRead) error {
	s := &x.segs[i]
	if !x.begun && !x.chained {
		// The epoch is derived from the first line's own bytes, which an
		// agent reading its lines itself does not give.
		first, _, err := ReadRange(s.path, s.size, s.size+got[0].Size, 1, 1)
		if err != nil || len(first) == 0 {
			return cmp.Or(err, io.ErrUnexpectedEOF)
		}
		x.epoch, x.begun = epochOf(x.desc, first[0], nil), true
	}
	for _, line := range got {
		x.indexLine(i, shown(line.Items, nil), line.Used)
		if t := TranscriptTitle(line.Title); t != "" {
			x.agentTitle = t
			x.title.Store(&t)
			x.titled = true
		}
		s.size += line.Size
		x.unsaved += line.Size
		x.dirty = true
		x.reachCut(i)
	}
	if p := x.reading.Load(); p != nil {
		x.reading.Store(&loadProgress{since: p.since, read: min(x.indexed(), p.total), total: p.total})
	}
	if x.unsaved >= indexChunk {
		// A long first reading is kept as it goes, not lost to a restart.
		x.save()
	}
	return nil
}

// indexLine records the items projected from a line, which starts where
// segment seg's indexed bytes end, and what its requests used; lines come
// in order.
func (x *index) indexLine(seg int, items []*apppb.Item, used []Usage) {
	at := x.segs[seg].size
	for k, it := range items {
		if !x.marked || x.items-x.last.Item >= markItems || seg != x.last.Seg || at-x.last.Line >= markBytes {
			x.last, x.marked = TranscriptMark{Item: x.items, Seg: seg, Line: at, K: k}, true
			x.marks = append(x.marks, x.last)
		}
		if it.GetUsage() != nil {
			for _, u := range used {
				if "usage:"+u.ID == it.GetId() {
					x.usage[x.items] = u
				}
			}
		}
		// Behind a tail, what is indexed was handed out from the tail.
		if x.tail == nil {
			if len(x.fresh) == maxFresh {
				x.fresh = append(x.fresh[:0], x.fresh[maxFresh/2:]...)
			}
			x.fresh = append(x.fresh, it.GetId())
		}
		x.tasks.feed(it)
		if u := it.GetUser(); u != nil && u.GetAttachedTo() == "" {
			x.lastUser, x.anyUser = x.items, true
		}
		x.items++
	}
}

// epochOf derives a transcript's epoch from its files and first line, so
// it survives Node restarts. A rewrite chains from the previous epoch
// instead.
func epochOf(desc, first, prev []byte) []byte {
	h := sha256.New()
	h.Write(desc)
	h.Write([]byte{0})
	h.Write(first)
	h.Write(prev)
	return h.Sum(nil)[:16]
}

// shown readies the items projected from a line to be sent, dropping
// items too large to send. The bytes of the n-th image of the k-th item
// are named blob(k, n); with blob nil, they are not named.
func shown(items []*apppb.Item, blob func(k, n int) string) []*apppb.Item {
	for i, it := range items {
		nameImages(it, func(n int) string {
			if blob == nil {
				return ""
			}
			return blob(i, n)
		}, nil)
		if proto.Size(it) > state.DefaultLimits().MaxValue {
			items[i] = &apppb.Item{Id: it.GetId()}
		}
	}
	return items
}

// readLine reads one newline-terminated line and the bytes it took. A line
// longer than maxLine comes back nil. An unfinished last line is io.EOF.
func readLine(r *bufio.Reader) ([]byte, int64, error) {
	var line []byte
	var n int64
	for {
		chunk, err := r.ReadSlice('\n')
		n += int64(len(chunk))
		if n <= maxLine {
			line = append(line, chunk...)
		}
		switch {
		case err == nil && n > maxLine:
			return nil, n, nil
		case err == nil:
			return line[:len(line)-1], n, nil
		case !errors.Is(err, bufio.ErrBufferFull):
			return nil, n, err
		}
	}
}

// priceUsage gives a usage item the model its request asked and what it
// cost, as u, the agent's own record of it, says, at the prices tp names.
func priceUsage(item *apppb.Usage, u Usage, p *prices.Prices, tp turnPrice) {
	item.Model = truncate(u.Model, maxTitle)
	item.Window = u.Window
	c := priceRequest(p, tp, u)
	if c.model != nil {
		item.Window = cmp.Or(u.Window, c.model.Window)
	}
	item.Unpriced = c.why
	item.Priced = c.why == apppb.UnpricedReason_UNPRICED_REASON_UNSPECIFIED
	if item.Priced {
		item.Cost, item.Saved, item.Estimated = c.cost.USD, c.cost.Saved, c.estimate
	}
}

func (t *transcripts) snapshot() priceSnapshot {
	s := priceSnapshot{catalog: t.prices()}
	if t.book != nil {
		s.book = t.book()
	}
	return s
}
