package app

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	translationsPrefix = "translations/"
	translationOrder   = "translations"
	pendingOrder       = "pending"
)

func translationsOf(session string) string { return translationsPrefix + session }

// Keep row names bounded even when an agent supplies a long item id.
// Queue operations never read or rewrite the bodies of display copies.
func copyKey(v *apppb.TranslationCopy) string {
	if v.Outgoing {
		return "translation:out:" + turnID(v.Entry)
	}
	return fmt.Sprintf("translation:in:%s:%x", v.Turn, sha256.Sum256([]byte(v.Item)))
}

// Both transaction readers and a guest's committed snapshot walk the
// same directory and byte offsets.
type copyReader func(string) ([]byte, bool, error)

func (q *sessionQueue) copyRows() copyReader {
	return func(id string) ([]byte, bool, error) {
		return q.tx.Get(translationsOf(q.session), id)
	}
}

func (get copyReader) cacheOrder(id string) (*apppb.TranslationCache, error) {
	b, ok, err := get(id)
	c := new(apppb.TranslationCache)
	if err != nil || !ok {
		return c, err
	}
	return c, proto.Unmarshal(b, c)
}

// The root holds the first block. Each subsequent row starts at the
// preceding source byte length. A terminal empty block marks a cutoff.
func partKey(key string, offset int) string {
	if offset == 0 {
		return key
	}
	return key + ":part:" + strconv.Itoa(offset)
}

func (get copyReader) walkCopy(key string, visit func(string, *apppb.TranslationCopy, int) error) error {
	for offset := 0; ; {
		id := partKey(key, offset)
		b, ok, err := get(id)
		if err != nil || !ok {
			return err
		}
		v := new(apppb.TranslationCopy)
		if err := proto.Unmarshal(b, v); err != nil {
			return err
		}
		if err := visit(id, v, len(b)+len(id)); err != nil {
			return err
		}
		if v.Outgoing || v.Source == "" {
			return nil
		}
		offset += len(v.Source)
	}
}

func (get copyReader) readCopy(key string) (*apppb.TranslationCopy, error) {
	var root *apppb.TranslationCopy
	var source, body strings.Builder
	err := get.walkCopy(key, func(_ string, part *apppb.TranslationCopy, _ int) error {
		if root == nil {
			root = part
		}
		source.WriteString(part.Source)
		body.WriteString(part.Text)
		root.Failed = root.Failed || part.Failed
		return nil
	})
	if root != nil {
		root.Source, root.Text = source.String(), body.String()
	}
	return root, err
}

func (q *sessionQueue) displayCopies(turn string) ([]*apppb.TranslationCopy, error) {
	return q.copyRows().displayCopies(turn)
}

func (get copyReader) displayCopies(turn string) ([]*apppb.TranslationCopy, error) {
	c, err := get.cacheOrder(translationOrder)
	if err != nil {
		return nil, err
	}
	if turn == "" {
		pending, err := get.cacheOrder(pendingOrder)
		if err != nil {
			return nil, err
		}
		c.Slots = append(c.Slots, pending.Slots...)
	}
	var copies []*apppb.TranslationCopy
	for _, slot := range c.Slots {
		if turn != "" && turn != slot.Turn {
			continue
		}
		v, err := get.readCopy(slot.Key)
		if err != nil {
			return nil, err
		}
		if v != nil {
			copies = append(copies, v)
		}
	}
	return copies, nil
}

// The two rolling totals are private to the Node. Only membership
// changes republish the directory to devices subscribed to this session.
const translationUsage = "translation-usage"

// Session tombstones may already have been compacted at startup. Archived
// sessions still have a row and keep their outstanding deliveries.
func (a *App) pruneTranslations(ctx context.Context, indexed map[string]*parentRow) error {
	return a.eachRow(ctx, translationUsage, func(row state.Row) error {
		if _, ok := indexed[row.ID]; ok {
			return nil
		}
		return a.srv.Update(ctx, func(tx state.Tx) error {
			if _, exists, err := tx.Get(sessions, row.ID); err != nil || exists {
				return err
			}
			if err := tx.Drop(translationsOf(row.ID)); err != nil {
				return err
			}
			return tx.Delete(translationUsage, row.ID)
		})
	})
}

func (q *sessionQueue) keepTranslation(v *apppb.TranslationCopy) error {
	return q.writeCopy(copyKey(v), v, 0, 0)
}

func (q *sessionQueue) writeCopy(key string, v *apppb.TranslationCopy, sourceAt, textAt int) error {
	c, err := q.copyRows().cacheOrder(translationOrder)
	if err != nil {
		return err
	}
	usage := new(apppb.TranslationUsage)
	b, ok, err := q.tx.Get(translationUsage, q.session)
	if err != nil {
		return err
	}
	if ok && len(b) != 0 {
		if err := proto.Unmarshal(b, usage); err != nil {
			return err
		}
	} else {
		for _, slot := range c.Slots {
			if err := q.copyRows().walkCopy(slot.Key, func(_ string, _ *apppb.TranslationCopy, size int) error {
				usage.Rows++
				usage.Bytes += uint32(size)
				return nil
			}); err != nil {
				return err
			}
		}
	}
	name := translationsOf(q.session)
	changed := false
	remove := func(i int) error {
		err := q.copyRows().walkCopy(c.Slots[i].Key, func(id string, _ *apppb.TranslationCopy, size int) error {
			usage.Bytes -= min(usage.Bytes, uint32(size))
			usage.Rows -= min(usage.Rows, 1)
			return q.tx.Delete(name, id)
		})
		c.Slots = slices.Delete(c.Slots, i, i+1)
		changed = true
		return err
	}
	index := slices.IndexFunc(c.Slots, func(slot *apppb.TranslationSlot) bool { return slot.Key == key })
	if index < 0 {
		// Eviction can overtake a slow stream. Republish its prefix once.
		sourceAt, textAt = 0, 0
	} else if sourceAt == 0 {
		if err := remove(index); err != nil {
			return err
		}
	}
	if v != nil {
		id := partKey(key, sourceAt)
		if sourceAt > 0 {
			v = &apppb.TranslationCopy{Source: v.Source[sourceAt:], Text: v.Text[textAt:], Failed: v.Failed}
			if _, exists, err := q.tx.Get(name, id); err != nil || exists {
				return err
			}
		} else {
			c.Slots = append(c.Slots, &apppb.TranslationSlot{Key: key, Turn: v.Turn})
			changed = true
		}
		if err := putMessage(q.tx, name, id, v); err != nil {
			return err
		}
		usage.Rows++
		usage.Bytes += uint32(len(id) + proto.Size(v))
	}
	// Bound deletes as well as bytes, even with many tiny paragraphs.
	for len(c.Slots) > 1 && (usage.Bytes > 384<<10 || usage.Rows > 1024 || len(c.Slots) > 256) {
		oldest := 0
		if c.Slots[0].Key == key {
			oldest++
		}
		if err := remove(oldest); err != nil {
			return err
		}
	}
	if changed {
		if err := putMessage(q.tx, name, translationOrder, c); err != nil {
			return err
		}
	}
	return putMessage(q.tx, translationUsage, q.session, usage)
}
