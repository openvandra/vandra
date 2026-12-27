package app

import (
	"context"
	"slices"
	"strings"
	"sync"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// One serial consumer per translating turn. Coalescing snapshots keeps a
// slow model off the live output path and bounds the work between tokens.
type replyTranslations struct {
	app           *App
	ctx           context.Context
	session, turn string
	settings      *apppb.TranslationSettings
	mu            sync.Mutex
	running       bool
	sealed        bool
	pending       *replyText
	last          replyText
	scan          replyScan
	recordedRange *replyRange

	// Only the serial consumer advances the transcript cursor.
	epoch []byte
	next  uint64

	// The current immutable prefix is owned by the same consumer.
	prefix *apppb.TranslationCopy
	blocks int
	capped bool
}

type replyRange struct {
	epoch       []byte
	start, head uint64
}
type replyText struct {
	item, text       string
	final, truncated bool
}

func replySnapshot(it *apppb.Item, final bool) replyText {
	body := it.GetAgent().Text
	return replyText{item: it.Id, text: truncate(body, maxPrompt), final: final, truncated: len(body) > maxPrompt}
}

func newReplies(a *App, ctx context.Context, id, turn string, s *apppb.TranslationSettings) *replyTranslations {
	if s == nil || s.Mine == s.Ai {
		return nil
	}
	return &replyTranslations{app: a, ctx: ctx, session: id, turn: turn, settings: s}
}

func (r *replyTranslations) offer(it *apppb.Item, final bool) {
	if r == nil || it.GetAgent() == nil || r.ctx.Err() != nil {
		return
	}
	v := replySnapshot(it, final)
	text := v.text
	if len(text) == 0 || it.Id == "" || len(it.Id) > maxItemID {
		return
	}
	if !final && !strings.Contains(text, "\n") {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if v == r.last {
		return
	}
	if r.last.item != it.Id || !strings.HasPrefix(text, r.last.text) {
		r.scan = replyScan{}
	}
	r.last = v
	if !final && !r.scan.ready(text) {
		return
	}
	r.pending = &v
	r.wake()
}

// Only the latest live snapshot is provisional. Every landed item stays
// in the transcript, so a slow translator needs a cursor, not a backlog
// of message bodies. Never wait for a model in publish or turn cleanup.
func (r *replyTranslations) recorded(record *apppb.Turn, epoch []byte, head uint64, final bool) {
	if r == nil || record.GetStartedMs() == 0 || r.ctx.Err() != nil || (record.Start != 0 && !slices.Equal(record.Epoch, epoch)) {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sealed {
		return
	}
	r.sealed = final
	r.recordedRange = &replyRange{epoch: slices.Clone(epoch), start: record.Start, head: head}
	r.wake()
}

// Called with r.mu held.
func (r *replyTranslations) wake() {
	if !r.running {
		r.running = true
		r.app.turns.Go(r.run)
	}
}

func (r *replyTranslations) run() {
	readOK := true
	for {
		r.mu.Lock()
		live, log := r.pending, r.recordedRange
		if (live == nil && log == nil) || r.ctx.Err() != nil {
			r.running = false
			sealed := r.sealed
			r.mu.Unlock()
			if sealed && readOK {
				r.forget()
			}
			return
		}
		r.pending, r.recordedRange = nil, nil
		r.mu.Unlock()
		if live != nil {
			r.process(*live)
		}
		if log != nil {
			readOK = r.consume(log)
		}
	}
}

// Consult durable copies on a new item, replacement or restart. While a
// live item grows, parse only the tail past the last stable line break.
func (r *replyTranslations) resume(v replyText, ends []int) *apppb.TranslationCopy {
	copy := &apppb.TranslationCopy{Turn: r.turn, Item: v.item}
	if err := r.app.srv.Update(r.ctx, func(tx state.Tx) error {
		q, err := loadQueue(tx, r.session)
		if err != nil || !proto.Equal(q.index.Translation, r.settings) {
			return errTranslation
		}
		// An agent may replace its provisional id on landing.
		copies, err := q.displayCopies(r.turn)
		if err != nil {
			return err
		}
		for _, old := range copies {
			// A final record may have overtaken a provisional snapshot.
			if !v.final && !old.Outgoing && old.Turn == r.turn && old.Item == v.item && strings.HasPrefix(old.Source, v.text) {
				return errTranslation
			}
			if !old.Outgoing && old.Turn == r.turn && len(old.Source) > len(copy.Source) &&
				stablePrefix(v.text, old.Source, ends) {
				copy = proto.CloneOf(old)
			}
		}
		return nil
	}); err != nil {
		return nil
	}
	if copy.Item != v.item {
		copy.Item = v.item
		if !r.store(copy, 0, 0) {
			return nil
		}
	}

	return copy
}

func (r *replyTranslations) process(v replyText) {
	copy := r.prefix
	offset := 0
	if copy != nil && copy.Item == v.item && strings.HasPrefix(v.text, copy.Source) {
		if r.capped || v.text == copy.Source {
			if !r.capped && v.truncated {
				r.markLimit(copy)
			}
			return
		}
		if strings.HasSuffix(copy.Source, "\n") {
			offset = len(copy.Source)
		}
	}
	ends := paragraphEnds(v.text[offset:], v.final || v.truncated)
	if len(ends) == 0 {
		return
	}
	if offset == 0 {
		copy = r.resume(v, ends)
		if copy == nil {
			return
		}
		r.prefix = copy
		r.blocks = 0
		r.capped = false
	}
	if v.truncated && v.text == copy.Source {
		r.markLimit(copy)
		return
	}
	for _, pos := range ends {
		end := pos + offset
		if end <= len(copy.Source) {
			r.blocks++
			continue
		}
		if r.blocks >= 64 || len(copy.Text) >= 2*maxPrompt {
			r.markLimit(copy)
			return
		}
		part := v.text[len(copy.Source):end]
		// Leading whitespace can make a code block or nested list.
		body := strings.TrimRight(part, "\r\n")
		if v.truncated && end == len(v.text) {
			// The byte limit may split a Markdown block. Preserve that
			// block and the rest of the original transcript verbatim.
			copy.Failed = true
		} else if strings.TrimSpace(body) != "" {
			select {
			case r.app.replySlots <- struct{}{}:
			case <-r.ctx.Done():
				return
			}
			result, err := r.app.translate(r.ctx, r.session, r.settings, "in", body, nil)
			<-r.app.replySlots
			if r.ctx.Err() != nil {
				return
			}
			if err != nil {
				copy.Failed = true
			} else {
				part = result + part[len(body):]
			}
		}
		sourceAt, textAt := len(copy.Source), len(copy.Text)
		copy.Text += part
		copy.Source = v.text[:end]
		if !r.store(copy, sourceAt, textAt) {
			r.prefix = nil
			return
		}
		r.blocks++
	}
	r.capped = v.truncated
}

func (r *replyTranslations) markLimit(copy *apppb.TranslationCopy) {
	copy.Failed = true
	r.capped = r.store(copy, len(copy.Source), len(copy.Text))
	if !r.capped {
		r.prefix = nil
	}
}
