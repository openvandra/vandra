package app

import (
	"context"
	"crypto/rand"
	"strings"
	"sync"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	liveLogPrefix = "live-log/"
	// maxLiveLogBytes bounds the entries a live log keeps past its last
	// checkpoint; the checkpoint itself is bounded by the items held.
	maxLiveLogBytes = 1 << 20
	// maxLiveItems and maxLiveItemBytes bound the items a live log holds,
	// maxLiveLogs and maxLiveTotal the logs held at once and all they hold
	// together. A turn that would go past any of them is refused until it
	// ends: its readers are told "full", and follow only the transcript
	// until then.
	maxLiveItems     = 64
	maxLiveItemBytes = 1 << 20
	maxLiveLogs      = 256
	maxLiveTotal     = 64 << 20
)

func liveLog(session string) string { return liveLogPrefix + session }

// liveLogs serves live-log/<session>: the items of a session's turn still
// being written, by what changes, as appended text where an item only
// grows, so a reader is not sent a streamed reply again with each update. Read from its start a log gives
// every item held, so a reader that fell behind or starts over needs
// nothing else.
type liveLogs struct {
	mu   sync.Mutex
	logs map[string]*liveLogOf
	// total is what all logs hold, entries and items.
	total int
	// refused are the turns refused a log, by session, each until it
	// ends: at most one a session, as a session runs one turn at a time.
	refused map[string]*turn
}

type liveLogOf struct {
	// owner is the turn whose items it holds.
	owner   *turn
	epoch   [16]byte
	start   uint64
	entries [][]byte
	bytes   int
	// held is the size of the last checkpoint.
	held int
	// order and items are the items held, in the order they came, and
	// itemBytes their size.
	order     []string
	items     map[string]*apppb.Item
	itemBytes int
}

func newLiveLogs() *liveLogs {
	return &liveLogs{logs: map[string]*liveLogOf{}, refused: map[string]*turn{}}
}

func (l *liveLogOf) size() int { return l.bytes + l.itemBytes }

// put records item as session's live item of turn t, in place of
// replaces if set, and reports whether the log changed. The first item of
// a turn starts the log anew under a new epoch, whatever an earlier turn
// left in it.
func (ls *liveLogs) put(session string, t *turn, item *apppb.Item, replaces string) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if r, ok := ls.refused[session]; ok {
		if r == t {
			return false
		}
		delete(ls.refused, session)
	}
	l := ls.logs[session]
	if l != nil && l.owner != t {
		ls.letGo(session)
		l = nil
	}
	if l == nil {
		if len(ls.logs) >= maxLiveLogs {
			return ls.refuse(session, t)
		}
		l = &liveLogOf{owner: t, items: map[string]*apppb.Item{}}
		_, _ = rand.Read(l.epoch[:])
		ls.logs[session] = l
	}
	before := l.size()
	l.put(item, replaces)
	ls.total += l.size() - before
	if ls.total > maxLiveTotal || len(l.items) > maxLiveItems || l.itemBytes > maxLiveItemBytes {
		return ls.refuse(session, t)
	}
	return true
}

func (l *liveLogOf) put(item *apppb.Item, replaces string) {
	id := item.GetId()
	if replaces != "" && replaces != id {
		l.drop(replaces)
	}
	prev := l.items[id]
	item = proto.CloneOf(item)
	boundRunning(item)
	entry := &apppb.LiveEntry{Change: &apppb.LiveEntry_Whole{Whole: item}}
	if prev != nil {
		grown, ok := appended(prev, item)
		switch {
		case ok && grown == "":
			return
		case ok:
			entry = &apppb.LiveEntry{Change: &apppb.LiveEntry_Append{Append: &apppb.LiveAppend{Id: id, From: uint64(len(liveText(prev))), Text: grown}}}
		}
		l.itemBytes -= proto.Size(prev)
	} else {
		l.order = append(l.order, id)
	}
	l.items[id] = item
	l.itemBytes += proto.Size(item)
	l.add(entry)
}

// refuse lets go of session's log, if any, and refuses it to turn t until
// t ends. Its readers are told so.
func (ls *liveLogs) refuse(session string, t *turn) bool {
	ls.letGo(session)
	ls.refused[session] = t
	return true
}

func (ls *liveLogs) letGo(session string) {
	if l := ls.logs[session]; l != nil {
		ls.total -= l.size()
		delete(ls.logs, session)
	}
}

// drop records that session's items ids of turn t are no longer live,
// and reports whether the log changed. A log left with no items is let
// go: one taken up again starts under another epoch, which tells its
// readers to start over.
func (ls *liveLogs) drop(session string, t *turn, ids ...string) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	l := ls.logs[session]
	if l == nil || l.owner != t {
		return false
	}
	before := l.size()
	changed := false
	for _, id := range ids {
		changed = l.drop(id) || changed
	}
	ls.total += l.size() - before
	if len(l.items) == 0 {
		ls.letGo(session)
		return true
	}
	return changed
}

// adopt gives turn t, which follows again a turn the Node lost track of,
// what session's log or refusal is held for that one: its items are still
// live, and t ends them. A session runs one turn at a time, so what is
// held is that turn's.
func (ls *liveLogs) adopt(session string, t *turn) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if _, ok := ls.refused[session]; ok {
		ls.refused[session] = t
	}
	if l := ls.logs[session]; l != nil {
		l.owner = t
	}
}

// end lets session's log go, turn t over; a log a later turn took up
// stays.
func (ls *liveLogs) end(session string, t *turn) bool {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if r, ok := ls.refused[session]; ok && r == t {
		delete(ls.refused, session)
		return true
	}
	l := ls.logs[session]
	if l == nil || l.owner != t {
		return false
	}
	ls.letGo(session)
	return true
}

func (l *liveLogOf) drop(id string) bool {
	it, ok := l.items[id]
	if !ok {
		return false
	}
	l.itemBytes -= proto.Size(it)
	delete(l.items, id)
	for i, o := range l.order {
		if o == id {
			l.order = append(l.order[:i], l.order[i+1:]...)
			break
		}
	}
	l.add(&apppb.LiveEntry{Change: &apppb.LiveEntry_Drop{Drop: id}})
	return true
}

// add appends e. Past maxLiveLogBytes, or twice its last checkpoint, the
// log starts again at a checkpoint of every item held, whole, which
// already includes e. It starts under a new epoch, so that every reader
// starts over from it, even one that had read all there was before:
// what e drops is in no entry it would read.
func (l *liveLogOf) add(e *apppb.LiveEntry) {
	b, _ := proto.Marshal(e)
	if l.bytes+len(b) <= max(maxLiveLogBytes, 2*l.held) {
		l.entries = append(l.entries, b)
		l.bytes += len(b)
		return
	}
	_, _ = rand.Read(l.epoch[:])
	l.start = 0
	l.entries, l.bytes = nil, 0
	for _, id := range l.order {
		b, _ := proto.Marshal(&apppb.LiveEntry{Change: &apppb.LiveEntry_Whole{Whole: l.items[id]}})
		l.entries = append(l.entries, b)
		l.bytes += len(b)
	}
	l.held = l.bytes
}

// appended returns the text next adds to prev, if next is prev with only
// its text grown, ok false otherwise.
func appended(prev, next *apppb.Item) (string, bool) {
	if prev.GetAtMs() != next.GetAtMs() {
		return "", false
	}
	var was, now string
	switch k := next.GetKind().(type) {
	case *apppb.Item_Agent:
		p, ok := prev.GetKind().(*apppb.Item_Agent)
		if !ok {
			return "", false
		}
		was, now = p.Agent.GetText(), k.Agent.GetText()
	case *apppb.Item_Reasoning:
		p, ok := prev.GetKind().(*apppb.Item_Reasoning)
		if !ok {
			return "", false
		}
		was, now = p.Reasoning.GetText(), k.Reasoning.GetText()
	case *apppb.Item_ToolResult:
		p, ok := prev.GetKind().(*apppb.Item_ToolResult)
		if !ok || !p.ToolResult.GetRunning() || !k.ToolResult.GetRunning() {
			return "", false
		}
		before, after := proto.CloneOf(p.ToolResult), proto.CloneOf(k.ToolResult)
		before.Output, after.Output = "", ""
		if !proto.Equal(before, after) {
			return "", false
		}
		was, now = p.ToolResult.GetOutput(), k.ToolResult.GetOutput()
	default:
		return "", false
	}
	if !strings.HasPrefix(now, was) || len(now) > len(was) && !utf8.RuneStart(now[len(was)]) {
		return "", false
	}
	return now[len(was):], true
}

// liveText is the text of an agent message or reasoning, or the output
// of a running tool result.
func liveText(it *apppb.Item) string {
	if r := it.GetReasoning(); r != nil {
		return r.GetText()
	}
	if r := it.GetToolResult(); r != nil {
		return r.GetOutput()
	}
	return it.GetAgent().GetText()
}

// held returns copies of the items session's log holds, in order.
func (ls *liveLogs) held(session string) []*apppb.Item {
	items, _, _, _ := ls.place(session)
	return items
}

// place returns copies of the items session's log holds, in order, and
// where the log is: its epoch and head, as ReadLog would answer them, and
// whether it is refused.
func (ls *liveLogs) place(session string) (items []*apppb.Item, epoch [16]byte, head uint64, full bool) {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if _, ok := ls.refused[session]; ok {
		return nil, epoch, 0, true
	}
	l := ls.logs[session]
	if l == nil {
		return nil, epoch16([]byte{0}), 0, false
	}
	items = make([]*apppb.Item, 0, len(l.order))
	for _, id := range l.order {
		items = append(items, proto.CloneOf(l.items[id]))
	}
	return items, l.epoch, l.start + uint64(len(l.entries)), false
}

// ReadLog serves live logs to members and the Network's other Nodes,
// who may read the transcripts they follow on from.
func (ls *liveLogs) ReadLog(_ context.Context, _ keywire.Peer, log string, from uint64, limit, maxBytes int) (state.LogPage, error) {
	session := strings.TrimPrefix(log, liveLogPrefix)
	ls.mu.Lock()
	defer ls.mu.Unlock()
	if _, ok := ls.refused[session]; ok {
		return state.LogPage{}, &state.Rejection{Code: "full", Message: "the Node follows too much live to follow this turn's; follow the transcript until the turn ends"}
	}
	l := ls.logs[session]
	if l == nil {
		return state.LogPage{Epoch: epoch16([]byte{0})}, nil
	}
	page := state.LogPage{Epoch: l.epoch, Start: l.start, Head: l.start + uint64(len(l.entries))}
	if from < page.Start || from >= page.Head {
		return page, nil
	}
	size := 0
	for _, e := range l.entries[from-l.start:] {
		if len(page.Entries) == limit || len(page.Entries) > 0 && size+len(e) > maxBytes {
			break
		}
		page.Entries = append(page.Entries, e)
		size += len(e)
	}
	return page, nil
}
