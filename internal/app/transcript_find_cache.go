package app

import (
	"sync"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// Keep only a bounded set of recorded prefix counts. Live replies are
// counted afresh, since their text can change without advancing the log.
type findCache struct {
	mu     sync.Mutex
	recent []findPrefix
}

type findPrefix struct {
	session, text, cut string
	epoch              [16]byte
	start, next        uint64
	item               string
	occurrence         uint32
	index              uint64
	match              *apppb.TranscriptMatch
	// For every live item present at the scan, whether it was not yet
	// recorded. A new live id needs its overlap with the prefix checked.
	pending map[string]bool
}

func (c *findCache) resume(req *apppb.TranscriptFind, cut string, page state.LogPage, pending map[string]bool) (*apppb.TranscriptMatch, uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := len(c.recent) - 1; i >= 0; i-- {
		prefix := c.recent[i]
		if prefix.session != req.Session || prefix.text != req.Text || prefix.cut != cut || prefix.epoch != page.Epoch || prefix.start != page.Start || prefix.next > page.Head {
			continue
		}
		same := prefix.item == req.Item && prefix.occurrence == req.Occurrence && prefix.index == req.Index
		selected := req.Item != "" && req.Item == prefix.match.Item && req.Occurrence == prefix.match.Occurrence
		if !same && !selected {
			continue
		}
		for id := range pending {
			if _, ok := prefix.pending[id]; !ok {
				return nil, page.Start
			}
		}
		for id := range pending {
			pending[id] = prefix.pending[id]
		}
		return proto.CloneOf(prefix.match), prefix.next
	}
	return nil, page.Start
}

func (c *findCache) remember(req *apppb.TranscriptFind, cut string, head state.LogPage, match *apppb.TranscriptMatch, pending map[string]bool) {
	if len(pending) > 512 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.recent) == 16 {
		c.recent = c.recent[1:]
	}
	c.recent = append(c.recent, findPrefix{
		session: req.Session, text: req.Text, cut: cut,
		epoch: head.Epoch, start: head.Start, next: head.Head,
		item: req.Item, occurrence: req.Occurrence, index: req.Index,
		match: proto.CloneOf(match), pending: pending,
	})
}
