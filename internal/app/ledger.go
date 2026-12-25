package app

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/prices"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// ledgerEvery is how often the agents' records are looked at again
	// without being asked to.
	ledgerEvery = 15 * time.Second
	// ledgerTimeout bounds one agent's listing of its files.
	ledgerTimeout = 30 * time.Second
	// maxReaders bounds the files read at once; each holds up to one line.
	maxReaders = 4
	// maxSeen bounds the request ids remembered to count each once; past
	// it, requests count however often they are seen.
	maxSeen = 1 << 20
	// hourDays is how far back usage is kept by hour.
	hourDays = 400
	// maxModels bounds the models of one session's usage.
	maxModels = 64
)

// ledger sums what the agents' models used, from their records, into the
// "usage" and "usage-hours" collections. Only its loop touches it.
type ledger struct {
	files map[string]*ledgerFile // by agent id and path
	// seen holds the requests counted, by seenKey.
	seen     map[uint64]struct{}
	sessions map[string]*apppb.SessionUsage
	hours    map[string]*apppb.HourUsage
	dirty    map[string]struct{} // "usage" or "usage-hours" rows, as collection + "\x00" + id
	// latest is when each session's main conversation last asked a model.
	latest map[string]time.Time
	// rooted is the sessions whose cwd came from their main conversation:
	// where it started, not where its shell has since moved.
	rooted map[string]bool
	// spans are the turns through endpoints of the sessions Vandra
	// continues, by agent and native id.
	spans map[string]*turnSpans
	// prices are those the sums were made with, and pricesSum their
	// content, once known.
	prices      *prices.Prices
	pricesSum   [32]byte
	pricesKnown bool
	// book is how each provider is priced, and bookSum how it was when
	// the sums were made, once known.
	book      *priceBook
	bookSum   [32]byte
	bookKnown bool
	// read marks that a pass changed the sums since the last snapshot.
	read bool
	// passed marks that a pass has listed the files once.
	passed bool
}

// ledgerFile is how far one file has been read, and its meter's state.
type ledgerFile struct {
	agent string
	// reader is the agent, which reads the file's lines for its meter.
	reader Agent
	LedgerFile
	size  int64
	mod   time.Time
	pos   int64
	meter Meter
}

func newLedger() *ledger {
	return &ledger{
		files:    map[string]*ledgerFile{},
		seen:     map[uint64]struct{}{},
		sessions: map[string]*apppb.SessionUsage{},
		hours:    map[string]*apppb.HourUsage{},
		dirty:    map[string]struct{}{},
		latest:   map[string]time.Time{},
		rooted:   map[string]bool{},
		spans:    map[string]*turnSpans{},
	}
}

// pokeLedger asks the ledger loop to look at the records again soon, as
// after a turn wrote to them.
func (a *App) pokeLedger() {
	select {
	case a.ledgerPoke <- struct{}{}:
	default:
	}
}

// ledgerLoop follows the agents' records until ctx ends.
func (a *App) ledgerLoop(ctx context.Context) {
	l := newLedger()
	if a.LedgerCache != "" {
		if _, err := l.restore(a.LedgerCache, a); err != nil {
			slog.Warn("ledger snapshot unread", "error", err)
		}
	}
	var saved time.Time
	snapshot := func() {
		// Only with every sum published: the snapshot stands for the rows.
		if a.LedgerCache == "" || !l.read || len(l.dirty) > 0 {
			return
		}
		if err := l.save(a.LedgerCache); err != nil {
			slog.Warn("ledger snapshot unsaved", "error", err)
			return
		}
		l.read, saved = false, time.Now()
	}
	defer snapshot()
	t := time.NewTicker(ledgerEvery)
	defer t.Stop()
	for {
		if err := l.pass(ctx, a); err != nil && ctx.Err() == nil {
			slog.Warn("usage not read", "error", err)
		}
		if time.Since(saved) >= snapshotEvery {
			snapshot()
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.ledgerPoke:
		}
	}
}

type listedFile struct {
	agent string
	LedgerFile
	st os.FileInfo
}

// pass reads what the agents' records gained since the last pass and
// publishes the rows that changed. A file that shrank or went away was
// rewritten, and every sum is made again from the start.
func (l *ledger) pass(ctx context.Context, a *App) error {
	// Other prices make every sum again; the same read again do not.
	if c := a.prices.Load(); c != l.prices {
		sum := c.Sum()
		if l.pricesKnown && sum != l.pricesSum {
			l.reset()
		}
		l.prices, l.pricesSum, l.pricesKnown = c, sum, true
	}
	// So does another way of pricing a provider.
	book, err := a.loadPriceBook(ctx)
	if err != nil {
		return err
	}
	a.priceBook.Store(book)
	if l.bookKnown && book.sum != l.bookSum {
		l.reset()
	}
	l.book, l.bookSum, l.bookKnown = book, book.sum, true
	var listed []listedFile
	failed := map[string]bool{}
	for _, o := range a.offeredNow() {
		m, ok := as[Metered](o.Agent)
		if !ok {
			continue
		}
		c, cancel := context.WithTimeout(ctx, ledgerTimeout)
		files, err := m.Ledger(c)
		cancel()
		if err != nil {
			// Its files are left as they were, not taken for gone.
			failed[o.ID] = true
			continue
		}
		for _, f := range files {
			if st, err := os.Stat(f.Path); err == nil && st.Mode().IsRegular() {
				listed = append(listed, listedFile{o.ID, f, st})
			}
		}
	}
	present := map[string]struct{}{}
	rewritten := false
	for _, f := range listed {
		key := f.agent + "\x00" + f.Path
		present[key] = struct{}{}
		if old := l.files[key]; old != nil && f.st.Size() < old.pos {
			rewritten = true
		}
	}
	for key, f := range l.files {
		if _, ok := present[key]; !ok && !failed[f.agent] {
			rewritten = true
		}
	}
	if rewritten {
		l.reset()
	}
	var grown []*ledgerFile
	for _, f := range listed {
		key := f.agent + "\x00" + f.Path
		// The agent may have been retired since it listed the file, or
		// replaced by another generation, which reads it from now on.
		ag := a.agent(f.agent)
		m, ok := as[Metered](ag)
		if !ok {
			continue
		}
		lf := l.files[key]
		if lf == nil {
			lf = &ledgerFile{agent: f.agent, LedgerFile: f.LedgerFile, meter: m.Meter()}
			l.files[key] = lf
		}
		lf.reader = ag
		if f.st.Size() != lf.size || !f.st.ModTime().Equal(lf.mod) {
			lf.size, lf.mod = f.st.Size(), f.st.ModTime()
			grown = append(grown, lf)
		}
	}
	// A conversation begun or gone on outside Vandra since the last pass:
	// its history, and what its readers follow, are behind. A watcher may
	// have missed it.
	if l.passed && slices.ContainsFunc(grown, func(f *ledgerFile) bool { return f.Main }) {
		a.pokeHistory()
	}
	l.passed = true
	a.followAll(ctx)
	// Main conversations first, so a session's cwd is where it started
	// rather than where a subagent ran.
	slices.SortFunc(grown, func(x, y *ledgerFile) int {
		return cmp.Or(cmp.Compare(x.agent, y.agent), cmp.Compare(rank(x), rank(y)), cmp.Compare(x.Path, y.Path))
	})
	read := make([][]Usage, len(grown))
	sem := make(chan struct{}, min(maxReaders, runtime.NumCPU()))
	var wg sync.WaitGroup
	for i, f := range grown {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			read[i] = f.read()
		})
	}
	wg.Wait()
	// After the reads, so that a turn begun during them is known.
	ids := map[string]struct{}{}
	for i, f := range grown {
		if len(read[i]) > 0 {
			ids[pastID(f.agent, f.Native)] = struct{}{}
		}
	}
	if err := l.loadSpans(ctx, a, ids); err != nil {
		return err
	}
	l.read = l.read || len(grown) > 0
	now := time.Now()
	for i, f := range grown {
		for _, u := range read[i] {
			l.add(f, u, now)
		}
	}
	return l.publish(ctx, a)
}

func rank(f *ledgerFile) int {
	if f.Main {
		return 0
	}
	return 1
}

// reset forgets every file and sum; the rows published are cleared once
// the sums are made again.
func (l *ledger) reset() {
	l.read = true
	for id := range l.sessions {
		l.dirty[usage+"\x00"+id] = struct{}{}
	}
	for id := range l.hours {
		l.dirty[usageHours+"\x00"+id] = struct{}{}
	}
	clear(l.files)
	clear(l.seen)
	clear(l.sessions)
	clear(l.hours)
	clear(l.latest)
	clear(l.rooted)
	clear(l.spans)
}

// read feeds the file's lines from where it was left to its meter, up to
// the last whole line within its size.
func (f *ledgerFile) read() []Usage {
	var out []Usage
	// An unfinished last line is read once it ends; what an error leaves is
	// read on from at the next pass.
	_ = streamRange(context.Background(), f.reader, LineRange{Path: f.Path, From: f.pos, To: f.size}, false, f.meter, func(got []LineRead) error {
		for _, line := range got {
			f.pos += line.Size
			out = append(out, line.Used...)
		}
		return nil
	})
	return out
}

// compacted forgets how full f's session was, if at is after its latest
// request: the summary that replaced its context has not been read yet.
func (l *ledger) compacted(f *ledgerFile, at time.Time) {
	id := pastID(f.agent, f.Native)
	s := l.sessions[id]
	if s == nil || !f.Main || at.Before(l.latest[id]) {
		return
	}
	l.latest[id] = at
	s.Context = 0
	l.dirty[usage+"\x00"+id] = struct{}{}
}

// add counts u, from f, in its session's and its hour's sums.
func (l *ledger) add(f *ledgerFile, u Usage, now time.Time) {
	if u.Compacted {
		l.compacted(f, u.At)
		return
	}
	if u.ID != "" {
		key := seenKey(f.agent, u.ID)
		if _, ok := l.seen[key]; ok {
			return
		}
		if len(l.seen) < maxSeen {
			l.seen[key] = struct{}{}
		}
	}
	id := pastID(f.agent, f.Native)
	c := priceRequest(l.prices, l.book.request(l.spans[id].at(u.At.UnixMilli()), u), u)
	model := c.model

	s := l.sessions[id]
	if s == nil {
		s = &apppb.SessionUsage{Agent: f.agent, Native: f.Native}
		l.sessions[id] = s
	}
	if u.Cwd != "" && (s.Cwd == "" || f.Main && !l.rooted[id]) {
		s.Cwd = u.Cwd
		l.rooted[id] = f.Main
	}
	if f.Main && !u.Subagent && !u.At.Before(l.latest[id]) {
		l.latest[id] = u.At
		s.ContextMs = u.At.UnixMilli()
		s.Model, s.Context, s.Window = u.Model, u.Tokens.Prompt(), u.Window
		if u.Context != 0 {
			s.Context = max(u.Context, 0)
		}
		s.EstimatedWindow = s.Window == 0 && model != nil
		if s.EstimatedWindow {
			s.Window = model.Window
		}
	}
	s.UpdatedMs = max(s.UpdatedMs, u.At.UnixMilli())
	if m := modelOf(s, u.Model); m != nil {
		count(m, u.Tokens, c)
	}
	l.dirty[usage+"\x00"+id] = struct{}{}

	if u.At.Before(now.AddDate(0, 0, -hourDays)) {
		return
	}
	hour := u.At.Truncate(time.Hour).UnixMilli()
	sum := sha256.Sum256([]byte(s.Cwd))
	hid := strconv.FormatInt(hour, 10) + "/" + f.agent + "/" + hex.EncodeToString(sum[:8]) + "/" + truncate(u.Model, maxTitle)
	h := l.hours[hid]
	if h == nil {
		h = &apppb.HourUsage{HourMs: hour, Agent: f.agent, Cwd: s.Cwd, Usage: &apppb.ModelUsage{Model: u.Model, Tokens: &apppb.Tokens{}}}
		l.hours[hid] = h
	}
	count(h.Usage, u.Tokens, c)
	l.dirty[usageHours+"\x00"+hid] = struct{}{}
}

// Prompt is the request's whole prompt.
func (t Tokens) Prompt() int64 {
	return t.Input + t.CacheRead + t.CacheWrite + t.CacheWriteHour + t.CacheWriteUnstated
}

func modelOf(s *apppb.SessionUsage, model string) *apppb.ModelUsage {
	for _, m := range s.Models {
		if m.Model == model {
			return m
		}
	}
	if len(s.Models) == maxModels {
		return nil
	}
	m := &apppb.ModelUsage{Model: model, Tokens: &apppb.Tokens{}}
	s.Models = append(s.Models, m)
	return m
}

func count(m *apppb.ModelUsage, t Tokens, c charge) {
	m.Requests++
	m.Tokens.Input += t.Input
	m.Tokens.CacheRead += t.CacheRead
	m.Tokens.CacheWrite += t.CacheWrite + t.CacheWriteHour + t.CacheWriteUnstated
	m.Tokens.Output += t.Output
	if c.why == apppb.UnpricedReason_UNPRICED_REASON_UNSPECIFIED {
		m.Cost += c.cost.USD
		if c.estimate {
			m.Estimated += c.cost.USD
		}
		return
	}
	m.Unpriced++
	if m.Why == nil {
		m.Why = &apppb.UnpricedCounts{}
	}
	countWhy(m.Why, c.why)
}

// checkoutOf reads project ownership in the publishing transaction. A
// removed worktree, or one whose directory could not be read in time,
// keeps the checkout its hour row was published with.
func (l *ledger) checkoutOf(a *App, tx state.Tx, id string, sp spot, read bool) (string, error) {
	if read {
		c, _, err := a.placeIn(tx, sp)
		if err != nil {
			return "", err
		}
		if c != "" || sp.exists {
			return c, nil
		}
	}
	b, ok, err := tx.Get(usageHours, id)
	if err != nil || !ok {
		return "", err
	}
	old := &apppb.HourUsage{}
	if err := proto.Unmarshal(b, old); err != nil {
		return "", err
	}
	return old.GetCheckout(), nil
}

// ledgerBatch bounds the rows one publishing transaction writes, below
// the state's per-transaction limit: a first pass over long records
// changes many more.
const ledgerBatch = 1000

func (l *ledger) publish(ctx context.Context, a *App) error {
	for len(l.dirty) > 0 {
		batch := make([]string, 0, min(len(l.dirty), ledgerBatch))
		for key := range l.dirty {
			if len(batch) == ledgerBatch {
				break
			}
			batch = append(batch, key)
		}
		spots := a.looking.look(ctx, l.dirsOf(batch))
		if err := a.srv.Update(ctx, func(tx state.Tx) error {
			for _, key := range batch {
				if err := l.publishRow(a, tx, key, spots); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return err
		}
		for _, key := range batch {
			delete(l.dirty, key)
		}
	}
	return nil
}

// dirsOf names the directories the hour rows of batch are placed by, once
// each.
func (l *ledger) dirsOf(batch []string) []string {
	seen := map[string]struct{}{}
	var dirs []string
	for _, key := range batch {
		coll, id, _ := strings.Cut(key, "\x00")
		if h := l.hours[id]; coll == usageHours && h != nil {
			if _, ok := seen[h.GetCwd()]; !ok {
				seen[h.GetCwd()] = struct{}{}
				dirs = append(dirs, h.GetCwd())
			}
		}
	}
	return dirs
}

func (l *ledger) publishRow(a *App, tx state.Tx, key string, spots map[string]spot) error {
	coll, id, _ := strings.Cut(key, "\x00")
	var row proto.Message
	if coll == usage {
		if s := l.sessions[id]; s != nil {
			row = s
		}
	} else if h := l.hours[id]; h != nil {
		sp, read := spots[h.GetCwd()]
		c, err := l.checkoutOf(a, tx, id, sp, read)
		if err != nil {
			return err
		}
		h.Checkout = c
		row = h
	}
	if row == nil {
		return tx.Delete(coll, id)
	}
	b, err := proto.Marshal(row)
	if err != nil {
		return err
	}
	return tx.Put(coll, id, b)
}
