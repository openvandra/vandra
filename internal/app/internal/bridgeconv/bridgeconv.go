// Package bridgeconv keeps an engine's run in step with the bridged
// conversation it answers: whether a request goes on from where the run
// is, what to give the run, and the tool calls it waits on.
package bridgeconv

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

func hash(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// Settings digests how turn asks to be answered: a run started otherwise
// is restarted, to go on as asked. The bound on the answer is not one of
// them: an engine answers within its own model's.
func Settings(turn *apppb.BridgeTurn) string {
	h := sha256.New()
	h.Write([]byte(turn.GetModel() + "\x00" + turn.GetEffort() + "\x00" + turn.GetSystem() + "\x00"))
	for _, t := range turn.GetTools() {
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(t)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Part is a piece of a message from the user: text or an image.
type Part struct {
	Text  string
	Image *apppb.BridgeImage
}

// Answer is a tool call's result as the run's model reads it.
type Answer struct {
	Text   string
	Images []*apppb.BridgeImage
	Failed bool
}

// Input is what a request gives a run: a message from the user, answers to
// the calls it waits on, or both when user input arrives beside tool results.
type Input struct {
	Message []Part
	Answers map[string]Answer
}

// FoldMessageIntoAnswers appends any Message parts to the last pending tool
// answer, for engines that cannot take a user message alongside parked calls.
func (in *Input) FoldMessageIntoAnswers(pending []string) {
	if len(in.Answers) == 0 || len(in.Message) == 0 || len(pending) == 0 {
		return
	}
	last := pending[len(pending)-1]
	a := in.Answers[last]
	var extra []string
	for _, part := range in.Message {
		if part.Image != nil {
			a.Images = append(a.Images, part.Image)
		} else if part.Text != "" {
			extra = append(extra, part.Text)
		}
	}
	if len(extra) != 0 {
		a.Text += "\n\n" + strings.Join(extra, "\n\n")
	}
	in.Answers[last] = a
	in.Message = nil
}

// Conversation is what a run has been given and said, as far as the
// requester sees it.
type Conversation struct {
	// digest is of the requester's own items served so far, calls the ids
	// of the calls in the conversation, pending those of the last answer
	// still to be answered.
	digest  string
	calls   []string
	pending []string
	// failed digests the requester's own items of a request the run took
	// but whose answer failed, the model's turn ended with nothing said;
	// given counts them. Its retry goes on from there.
	failed string
	given  int
	// seen are the prefixes of the requester's own items it was given
	// last: a turn that does not follow says where it diverged.
	seen []uint64
	// oneShot marks a run whose last served turn had no prior history and
	// offered no tools (such as a standalone title or classifier query).
	oneShot bool
	request string
}

// State is a Conversation as an engine keeps it beside the session it
// resumes: digests and call ids only.
type State struct {
	Digest         string
	Calls, Pending []string
}

// State is c as it is stored.
func (c *Conversation) State() State {
	return State{Digest: c.digest, Calls: slices.Clip(slices.Clone(c.calls)), Pending: slices.Clip(slices.Clone(c.pending))}
}

// Restore is the conversation s was stored of.
func Restore(s State) Conversation {
	return Conversation{digest: s.Digest, calls: slices.Clip(slices.Clone(s.Calls)), pending: slices.Clip(slices.Clone(s.Pending))}
}

// Pending are the calls of the last answer still to be answered.
func (c *Conversation) Pending() []string { return c.pending }

// OneShot reports whether c has only answered an opening turn with no
// prior history, no offered tools, and no pending tool calls.
func (c *Conversation) OneShot() bool { return c.oneShot && len(c.pending) == 0 }

// RequestDigest includes all messages, even the assistant's words and
// tool arguments. Checkpoint transport and sealing keys are not model input.
func RequestDigest(turn *apppb.BridgeTurn) string {
	if _, tail := split(turn.GetItems()); len(tail) == 0 {
		return ""
	}
	b, err := proto.MarshalOptions{Deterministic: true}.Marshal(&apppb.BridgeTurn{
		Conversation: turn.Conversation, Model: turn.Model, System: turn.System,
		Effort: turn.Effort, MaxTokens: turn.MaxTokens, Tools: turn.Tools, Items: turn.Items,
	})
	if err != nil {
		return ""
	}
	return hash(b)
}

// Resends is stricter than Follows because it can discard a pending run.
func (c *Conversation) Resends(request string) bool {
	return request != "" && c.failed == "" && request == c.request
}

func said(it *apppb.BridgeItem) bool {
	switch it.GetKind().(type) {
	case *apppb.BridgeItem_Assistant, *apppb.BridgeItem_Thinking, *apppb.BridgeItem_Call:
		return true
	}
	return false
}

// split cuts items after what the model said last: the conversation so far
// and what the requester added since.
func split(items []*apppb.BridgeItem) (history, tail []*apppb.BridgeItem) {
	last := -1
	for i, it := range items {
		if said(it) {
			last = i
		}
	}
	return items[:last+1], items[last+1:]
}

// ownDigest is of the items the requester wrote: what the model said is
// the engine's, and the requester may keep it otherwise than it was said.
func ownDigest(items []*apppb.BridgeItem) string {
	h := sha256.New()
	for _, it := range items {
		if !said(it) {
			b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(it)
			h.Write(b)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Thread digests how turn's conversation opens: its system prompt and
// what the requester said before the model first answered. Claude Code's
// subagents and side requests, named as their session's conversation,
// open otherwise, each on a thread of its own; a compacted conversation
// opens anew, as its next run does.
func Thread(turn *apppb.BridgeTurn) string {
	h := sha256.New()
	h.Write([]byte(turn.GetSystem()))
	h.Write([]byte{0})
	for _, it := range turn.GetItems() {
		if said(it) {
			break
		}
		b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(it)
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// prefixes are short digests of items' own at each point, for telling,
// without their content, where another turn's diverge.
func prefixes(items []*apppb.BridgeItem) []uint64 {
	h := sha256.New()
	var out []uint64
	for _, it := range items {
		if !said(it) {
			b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(it)
			h.Write(b)
			sum := h.Sum(nil)
			out = append(out, binary.BigEndian.Uint64(sum))
		}
	}
	return out
}

// diverged is the index of the first of items' own that differs from
// those prefixes were taken of, and its kind; -1 where none does.
func diverged(was []uint64, items []*apppb.BridgeItem) (int, string) {
	now := prefixes(items)
	own := make([]*apppb.BridgeItem, 0, len(now))
	for _, it := range items {
		if !said(it) {
			own = append(own, it)
		}
	}
	for i := range min(len(was), len(now)) {
		if was[i] != now[i] {
			return i, itemKind(own[i])
		}
	}
	if len(now) < len(was) {
		return len(now), "missing"
	}
	return -1, ""
}

func itemKind(it *apppb.BridgeItem) string {
	switch it.GetKind().(type) {
	case *apppb.BridgeItem_User:
		return "user"
	case *apppb.BridgeItem_Image:
		return "image"
	case *apppb.BridgeItem_Result:
		return "result"
	}
	return "other"
}

// threadDigests are the digests of items' own at each point: those of the
// conversations a run on the thread items go on may be at.
func threadDigests(items []*apppb.BridgeItem) map[string]bool {
	h := sha256.New()
	threads := map[string]bool{hex.EncodeToString(h.Sum(nil)): true}
	for _, it := range items {
		if !said(it) {
			b, _ := proto.MarshalOptions{Deterministic: true}.Marshal(it)
			h.Write(b)
			threads[hex.EncodeToString(h.Sum(nil))] = true
		}
	}
	return threads
}

func callIDs(items []*apppb.BridgeItem) []string {
	var ids []string
	for _, it := range items {
		if c := it.GetCall(); c != nil {
			ids = append(ids, c.GetId())
		}
	}
	return ids
}

// Follows tells whether turn goes on from where c is, and with what.
// Anything else (an edited or compacted conversation, results of calls
// not waited on) is for a new run.
func (c *Conversation) Follows(turn *apppb.BridgeTurn) (Input, bool) {
	in, reason := c.FollowReason(turn)
	return in, reason == ""
}

// FollowReason returns a content-free reason when turn cannot continue c.
func (c *Conversation) FollowReason(turn *apppb.BridgeTurn) (Input, string) {
	if c.failed != "" {
		return c.retry(turn)
	}
	history, tail := split(turn.GetItems())
	if ownDigest(history) != c.digest {
		return Input{}, "history_changed"
	}
	if !slices.Equal(callIDs(history), c.calls) {
		return Input{}, "calls_changed"
	}
	if len(tail) == 0 {
		return Input{}, "no_input"
	}
	var in Input
	for _, it := range tail {
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_Result:
			if in.Answers == nil {
				in.Answers = map[string]Answer{}
			}
			in.Answers[k.Result.GetCallId()] = answer(k.Result)
		case *apppb.BridgeItem_User:
			in.Message = append(in.Message, Part{Text: k.User})
		case *apppb.BridgeItem_Image:
			in.Message = append(in.Message, Part{Image: k.Image})
		}
	}
	if len(c.pending) == 0 {
		if in.Answers != nil || in.Message == nil {
			return Input{}, "unexpected_input"
		}
		return in, ""
	}
	if len(in.Answers) != len(c.pending) {
		return Input{}, "results_changed"
	}
	for _, id := range c.pending {
		if _, ok := in.Answers[id]; !ok {
			return Input{}, "results_changed"
		}
	}
	return in, ""
}

func answer(res *apppb.BridgeToolResult) Answer {
	return Answer{Text: res.GetText(), Images: res.GetImages(), Failed: res.GetError()}
}

// Failed records that the run took turn's input but its answer failed
// before anything final: the model's turn ended, nothing of it kept.
func (c *Conversation) Failed(turn *apppb.BridgeTurn) {
	c.failed, c.given, c.pending = ownDigest(turn.GetItems()), len(turn.GetItems()), nil
}

// retry follows a request after a failed one: the same items, then only
// what the requester added, as Claude Code does on an interrupted
// answer; or nothing added, asked on with goOn.
func (c *Conversation) retry(turn *apppb.BridgeTurn) (Input, string) {
	items := turn.GetItems()
	if len(items) < c.given || ownDigest(items[:c.given]) != c.failed || !slices.Equal(callIDs(items[:c.given]), c.calls) {
		return Input{}, "history_changed"
	}
	var in Input
	for _, it := range items[c.given:] {
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_User:
			in.Message = append(in.Message, Part{Text: k.User})
		case *apppb.BridgeItem_Image:
			in.Message = append(in.Message, Part{Image: k.Image})
		default:
			return Input{}, "retry_changed"
		}
	}
	if in.Message == nil {
		in.Message = []Part{{Text: GoOn}}
	}
	return in, ""
}

// GoOn asks a run on from where its conversation is, given nothing new.
const GoOn = "Continue from where you left off."

// Seed is what a new run for turn is given where the engine takes the
// conversation so far as its own history: that history, then what the
// requester added since. ok is false for a turn with no history, or one
// whose results would follow it, which Start tells instead.
func (c *Conversation) Seed(turn *apppb.BridgeTurn) (history []*apppb.BridgeItem, in Input, ok bool) {
	history, tail := split(turn.GetItems())
	if len(history) == 0 || slices.ContainsFunc(tail, func(it *apppb.BridgeItem) bool { return it.GetResult() != nil }) {
		return nil, Input{}, false
	}
	*c = Conversation{calls: callIDs(turn.GetItems())}
	for _, it := range tail {
		switch k := it.GetKind().(type) {
		case *apppb.BridgeItem_User:
			in.Message = append(in.Message, Part{Text: k.User})
		case *apppb.BridgeItem_Image:
			in.Message = append(in.Message, Part{Image: k.Image})
		}
	}
	return history, in, true
}

// Start is what a new run for turn is given: the conversation so far told
// in one message, then what the requester added, as the user's own.
func (c *Conversation) Start(turn *apppb.BridgeTurn) Input {
	*c = Conversation{calls: callIDs(turn.GetItems())}
	history, tail := split(turn.GetItems())
	hasResults := slices.ContainsFunc(tail, func(it *apppb.BridgeItem) bool { return it.GetResult() != nil })
	var in Input
	own := func(items []*apppb.BridgeItem) {
		for _, it := range items {
			switch k := it.GetKind().(type) {
			case *apppb.BridgeItem_User:
				in.Message = append(in.Message, Part{Text: k.User})
			case *apppb.BridgeItem_Image:
				in.Message = append(in.Message, Part{Image: k.Image})
			}
		}
	}
	if len(history) == 0 && !hasResults {
		own(tail)
		return in
	}
	var told strings.Builder
	var images []Part
	tell := func(items []*apppb.BridgeItem) {
		for _, it := range items {
			switch k := it.GetKind().(type) {
			case *apppb.BridgeItem_User:
				told.WriteString("User: " + k.User + "\n\n")
			case *apppb.BridgeItem_Image:
				images = append(images, Part{Image: k.Image})
				told.WriteString("User: [image " + strconv.Itoa(len(images)) + "]\n\n")
			case *apppb.BridgeItem_Assistant:
				told.WriteString("Assistant: " + k.Assistant + "\n\n")
			case *apppb.BridgeItem_Call:
				told.WriteString("Assistant called " + k.Call.GetName() + " (" + k.Call.GetId() + ") with " + k.Call.GetArguments() + "\n\n")
			case *apppb.BridgeItem_Result:
				status := "result"
				if k.Result.GetError() {
					status = "error"
				}
				text := k.Result.GetText()
				for _, img := range k.Result.GetImages() {
					images = append(images, Part{Image: img})
					text += " [image " + strconv.Itoa(len(images)) + "]"
				}
				told.WriteString("Tool " + status + " (" + k.Result.GetCallId() + "): " + strings.TrimSpace(text) + "\n\n")
			}
		}
	}
	tell(history)
	if hasResults {
		tell(tail)
		told.WriteString("Continue from there.")
	}
	in.Message = append(images, Part{Text: "<conversation_so_far>\n" + told.String() + "</conversation_so_far>"})
	if !hasResults {
		own(tail)
	}
	return in
}

// Resume is what a run that takes turn's conversation so far as its own
// history is given: that history, then what the requester added since, a
// message or the results of the calls the history ends on, as a run that
// went on from there would be given it. ok is false for a turn that adds
// neither.
func (c *Conversation) Resume(turn *apppb.BridgeTurn) (history []*apppb.BridgeItem, in Input, ok bool) {
	history, tail := split(turn.GetItems())
	*c = Conversation{digest: ownDigest(history), calls: callIDs(history), seen: prefixes(history)}
	if slices.ContainsFunc(tail, func(it *apppb.BridgeItem) bool { return it.GetResult() != nil }) {
		c.pending = callIDs(lastSaid(history))
	}
	in, ok = c.Follows(turn)
	return history, in, ok
}

// lastSaid is what the model said last in history: its last message.
func lastSaid(history []*apppb.BridgeItem) []*apppb.BridgeItem {
	i := len(history)
	for i > 0 && said(history[i-1]) {
		i--
	}
	return history[i:]
}

// Digest digests the requester's own items: alike for the same history.
func Digest(items []*apppb.BridgeItem) string { return ownDigest(items) }

// Served records turn as answered, with the calls emitted, up to stop.
func (c *Conversation) Served(turn *apppb.BridgeTurn, emitted []string, stop apppb.BridgeStopReason) {
	history, _ := split(turn.GetItems())
	c.digest = ownDigest(turn.GetItems())
	c.seen = prefixes(turn.GetItems())
	c.request = ""
	if stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
		c.request = RequestDigest(turn)
	}
	c.oneShot = len(history) == 0 && len(turn.GetTools()) == 0
	c.failed, c.given = "", 0
	c.calls = append(c.calls, emitted...)
	c.pending = nil
	if stop == apppb.BridgeStopReason_BRIDGE_STOP_REASON_TOOL {
		c.pending = slices.Clone(emitted)
	}
}

// Parking pairs the calls a run waits on with their results, which may
// come first.
type Parking struct {
	mu     sync.Mutex
	parked map[string]chan Answer
	early  map[string]Answer
}

// Deliver hands call id its result.
func (p *Parking) Deliver(id string, a Answer) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ch := p.parked[id]; ch != nil {
		delete(p.parked, id)
		ch <- a
		return
	}
	if p.early == nil {
		p.early = map[string]Answer{}
	}
	p.early[id] = a
}

// Wait waits for call id's result, until ctx ends.
func (p *Parking) Wait(ctx context.Context, id string) (Answer, error) {
	p.mu.Lock()
	if a, ok := p.early[id]; ok {
		delete(p.early, id)
		p.mu.Unlock()
		return a, nil
	}
	if p.parked == nil {
		p.parked = map[string]chan Answer{}
	}
	ch := make(chan Answer, 1)
	p.parked[id] = ch
	p.mu.Unlock()
	select {
	case a := <-ch:
		return a, nil
	case <-ctx.Done():
		p.mu.Lock()
		delete(p.parked, id)
		p.mu.Unlock()
		return Answer{}, ctx.Err()
	}
}
