package app

import (
	"context"
	"math"
	"regexp"
	"strings"
	"unicode/utf8"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const transcriptFindQuery = "transcript.find"

type transcriptFind struct{ a *App }

// Snapshot live items before taking the transcript head so a reply
// recorded during the scan cannot fall between the two.
func (q transcriptFind) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var req apppb.TranscriptFind
	if proto.Unmarshal(args, &req) != nil || !validID(req.Session) || !utf8.ValidString(req.Text) || len(req.Text) > maxSearchText || strings.TrimSpace(req.Text) == "" {
		return nil, invalid("transcript.find needs a session and 1 to 256 bytes of text")
	}
	if len(req.Item) > maxItemID {
		return nil, invalid("transcript.find item exceeds 256 bytes")
	}
	// Use the same Unicode simple folding as the search snippet.
	pattern := regexp.MustCompile("(?i)" + regexp.QuoteMeta(req.Text))
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	session, ok := q.a.storedSession(ctx, req.Session)
	if !ok {
		return nil, staleRead()
	}
	var cut string
	if session.Native == "" && session.ForkFrom != "" {
		cut = session.ForkAt
	}
	live := q.a.liveLogs.held(req.Session)
	pending := make(map[string]bool, len(live))
	for _, item := range live {
		pending[item.GetId()] = true
	}
	log := transcript(req.Session)
	head, err := q.a.transcripts.readLog(ctx, log, math.MaxUint64, 1, 1)
	if err != nil {
		return nil, err
	}
	result, from := q.a.findCache.resume(&req, cut, head, pending)
	cached := result != nil
	if !cached {
		result = &apppb.TranscriptMatch{Epoch: head.Epoch[:]}
	}
	anchored := req.Item != "" && req.Item == result.Item && result.Occurrence == req.Occurrence
	visit := func(item *apppb.Item, offset uint64) {
		body := item.GetUser().GetText()
		if item.GetAgent() != nil {
			body = item.GetAgent().GetText()
		}
		if body != "" {
			count := mentions(pattern, searchText(body))
			atItem := req.Item != "" && item.GetId() == req.Item && uint64(req.Occurrence) < count
			atIndex := result.Total <= req.Index && req.Index < result.Total+count
			if !anchored && (atItem || atIndex) {
				index := req.Index
				if atItem {
					anchored = true
					index = result.Total + uint64(req.Occurrence)
				}
				result.Index = index
				result.Item = item.GetId()
				result.Offset = offset
				result.Occurrence = uint32(index - result.Total)
			}
			result.Total += count
		}
	}
	foundCut := cached && cut != ""
recorded:
	for !foundCut && from < head.Head {
		page, err := q.a.transcripts.readLog(ctx, log, from, int(min(scanPage, head.Head-from)), maxFromBytes)
		if err != nil {
			return nil, err
		}
		if page.Epoch != head.Epoch || len(page.Entries) == 0 {
			return nil, staleRead()
		}
		for _, b := range page.Entries {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			var item apppb.Item
			if err := proto.Unmarshal(b, &item); err != nil {
				return nil, err
			}
			if _, ok := pending[item.GetId()]; ok {
				pending[item.GetId()] = false
			}
			visit(&item, from)
			from++
			if cut != "" && item.GetId() == cut {
				foundCut = true
				break recorded
			}
		}
	}
	if cut != "" && !foundCut {
		return nil, staleRead()
	}
	q.a.findCache.remember(&req, cut, head, result, pending)
	for _, item := range live {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if pending[item.GetId()] {
			visit(item, head.Head)
		}
	}
	return proto.Marshal(result)
}

// Count one match at a time so repeated text cannot allocate a slice
// proportional to the number of mentions.
func mentions(pattern *regexp.Regexp, body string) uint64 {
	var count uint64
	for {
		match := pattern.FindStringIndex(body)
		if match == nil {
			return count
		}
		count++
		body = body[match[1]:]
	}
}
