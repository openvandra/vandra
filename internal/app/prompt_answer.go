package app

import (
	"cmp"
	"context"
	"slices"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	promptAnswerCommand = "prompt.answer"
	promptListQuery     = "prompt.list"
)

// answerPrompt answers a pending prompt for the device that sent it: the
// first answer before the prompt's expiry wins, and only the device whose
// answer won is given the link to open.
func (a *App) answerPrompt(ctx context.Context, c state.Call) error {
	var m apppb.AnswerPrompt
	if proto.Unmarshal(c.Payload, &m) != nil {
		return invalid("malformed payload")
	}
	p, ok, err := loadPrompt(c.Tx, m.GetPrompt())
	if err != nil {
		return err
	}
	if !ok {
		return &state.Rejection{Code: "not_found", Message: "no prompt " + m.GetPrompt() + " on this Node"}
	}
	if p.GetLink() != nil && m.GetAction() != "open" && m.GetAction() != "dismiss" {
		return invalid("a link is answered open or dismiss")
	}
	closing := &apppb.PromptClosing{
		Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_ANSWERED, Action: m.GetAction(),
		AtMs: a.promptNow().UnixMilli(), By: c.Peer.Key[:],
	}
	if p, err = a.closePrompt(c.Tx, nil, p.GetId(), closing); err != nil {
		return err
	}
	reason := m.GetAction()
	if l := p.GetLink(); l != nil {
		reason += " " + l.GetHost()
	}
	if err := a.auditEvent(c.Tx, &apppb.AuditEvent{Kind: apppb.AuditKind_AUDIT_KIND_PROMPT_ANSWERED, Session: p.GetSessionId(), Reason: reason, By: c.Peer.Key[:]}); err != nil {
		return err
	}
	out := &apppb.PromptAnswered{}
	if m.GetAction() == "open" {
		out.Url = p.GetLink().GetUrl()
	}
	b, err := proto.Marshal(out)
	if err != nil {
		return err
	}
	return setCallResult(c, b)
}

// promptLister answers "prompt.list": this Node's prompts, pending first;
// for a token, only of sessions its scope reaches, and without what they
// say or link to.
type promptLister struct{ a *App }

func (l promptLister) Query(ctx context.Context, peer keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ListPrompts
	if proto.Unmarshal(args, &q) != nil {
		return nil, invalid("malformed request")
	}
	t, token := tokenFrom(ctx, peer)
	node := l.a.nodeURI()
	now := l.a.promptNow()
	var listed []*apppb.ListedPrompt
	reached := map[string]bool{}
	err := l.a.eachEntity(ctx, promptRows, func(b []byte) {
		p := &apppb.Prompt{}
		if proto.Unmarshal(b, p) != nil || q.GetSessionId() != "" && p.GetSessionId() != q.GetSessionId() {
			return
		}
		asRead(p, now)
		if token {
			in, seen := reached[p.GetSessionId()]
			if !seen {
				s, ok := l.a.storedSession(ctx, p.GetSessionId())
				in = ok && l.a.scopeReaches(t.GetScope(), s)
				reached[p.GetSessionId()] = in
			}
			if !in {
				return
			}
			withoutContent(p)
		}
		listed = append(listed, &apppb.ListedPrompt{Prompt: p, Session: l.a.sessionURI(p.GetSessionId()), Node: node})
	})
	if err != nil {
		return nil, err
	}
	return proto.Marshal(fitPrompts(listed, nil))
}

// withoutContent leaves out of p what its link says and links to.
func withoutContent(p *apppb.Prompt) {
	if l := p.GetLink(); l != nil {
		p.Kind = &apppb.Prompt_Link{Link: &apppb.LinkPrompt{}}
	}
}

// fitPrompts is listed within the size of an answer: the pending first,
// so that closed ones never crowd them out, each oldest first.
func fitPrompts(listed []*apppb.ListedPrompt, unreachable []string) *apppb.ListedPrompts {
	closed := func(p *apppb.ListedPrompt) int {
		if p.GetPrompt().GetClosed() != nil {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(listed, func(x, y *apppb.ListedPrompt) int {
		return cmp.Or(cmp.Compare(closed(x), closed(y)), cmp.Compare(x.GetPrompt().GetCreatedMs(), y.GetPrompt().GetCreatedMs()), cmp.Compare(x.GetPrompt().GetId(), y.GetPrompt().GetId()))
	})
	out := &apppb.ListedPrompts{Prompts: []*apppb.ListedPrompt{}, Unreachable: unreachable}
	size := 0
	for _, p := range listed {
		n := proto.Size(p) + 4
		if size+n > state.DefaultLimits().MaxQueryResult-16-unreachableSize(unreachable) {
			out.Partial = true
			break
		}
		out.Prompts = append(out.Prompts, p)
		size += n
	}
	return out
}

// mergePrompts is every Node's prompts for a token, without their
// content whatever a Node answered.
func mergePrompts(answers []fanAnswer, unreachable []string) *apppb.ListedPrompts {
	var all []*apppb.ListedPrompt
	partial := false
	for _, ans := range answers {
		var l apppb.ListedPrompts
		if ans.err != nil || proto.Unmarshal(ans.answer, &l) != nil {
			continue
		}
		for _, p := range l.GetPrompts() {
			withoutContent(p.GetPrompt())
		}
		all = append(all, l.GetPrompts()...)
		partial = partial || l.GetPartial()
	}
	out := fitPrompts(all, unreachable)
	out.Partial = out.Partial || partial
	return out
}
