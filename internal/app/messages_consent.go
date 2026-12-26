package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const (
	// notStarted is the code of a stop or change of a session the caller
	// did not start, which the user may still let it make.
	notStarted = "not_started"
	// consentAllow and consentDeny are the options of a consent request.
	consentAllow = "allow"
	consentDeny  = "deny"
	maxConsent   = 512
)

// consentTimeout bounds how long a consent request waits for the user.
var consentTimeout = 2 * time.Minute

var errConsentTimeout = errors.New("consent request timed out")

// mayActOn decides, in tx, whether c's agent may stop, change or archive
// session s without asking the user: s is one it started, or one started
// by those it started, or the user already let it. It is the one place
// this is decided; withConsent asks the user when it says no. It stays
// out of Authorize: it needs the target's row, read in the handler's
// transaction, and the asking goes through the calling turn.
func (a *App) mayActOn(tx state.Tx, c starter, s *apppb.Session) bool {
	return c.approved || a.startedBy(tx, s, c.uri)
}

// notStartedRefusal refuses an act on a session c's agent did not start:
// "a session <does> ..., and theirs, unless the user lets it".
func notStartedRefusal(does string) error {
	return &state.Rejection{Code: notStarted, Message: "a session " + does + ", and theirs, unless the user lets it"}
}

// withConsent runs act for c. If it reaches a session c did not start, it
// asks the user first, as a request of c's turn saying which session does
// what to which, and runs act again, approved, once they allow it.
func (a *App) withConsent(ctx context.Context, ask asker, c starter, tool string, target uri.URI, what, after string, args any, act func(starter) (string, error)) (string, error) {
	return a.withConsentInput(ctx, ask, c, tool, target, what, after, args, maxConsent, act)
}

func (a *App) withConsentInput(ctx context.Context, ask asker, c starter, tool string, target uri.URI, what, after string, args any, maxInput int, act func(starter) (string, error)) (string, error) {
	out, err := act(c)
	var rej *state.Rejection
	if !errors.As(err, &rej) || rej.Code != notStarted {
		return out, err
	}
	input, err := json.Marshal(args)
	if err != nil {
		return "", err
	}
	p := &apppb.Permission{Tool: tool, Node: true,
		Title: truncate(a.named(ctx, c.uri)+" wants to "+what+" "+a.named(ctx, target.String())+after, maxConsent),
		Options: []*apppb.Option{
			{Id: consentAllow, Label: "Allow", Kind: apppb.OptionKind_OPTION_KIND_ALLOW_ONCE},
			{Id: consentDeny, Label: "Deny", Kind: apppb.OptionKind_OPTION_KIND_REJECT},
		}}
	if len(input) <= maxInput {
		p.Input = string(input)
	} else {
		p.InputTruncated = true
	}
	// The calling turn is held while the user decides; one who does not
	// look must not hold it, and a batch of such calls, indefinitely.
	askCtx, cancel := context.WithTimeoutCause(ctx, consentTimeout, errConsentTimeout)
	defer cancel()
	got, err := ask(askCtx, &apppb.Request{Id: uri.NewID().String(), Kind: &apppb.Request_Permission{Permission: p}})
	if err != nil {
		if ctx.Err() == nil && errors.Is(context.Cause(askCtx), errConsentTimeout) {
			return "", &state.Rejection{Code: "consent_timeout", Message: fmt.Sprintf("the user did not answer within %s; the request was withdrawn, ask again when they are there", consentTimeout)}
		}
		return "", err
	}
	if got.Option != consentAllow {
		why := "the user did not allow it"
		if got.Message != "" {
			why += ": " + got.Message
		}
		return "", &state.Rejection{Code: "declined", Message: why}
	}
	c.approved = true
	return act(c)
}

// named is session u as a consent request names it: its title, project
// and Node.
func (a *App) named(ctx context.Context, u string) string {
	p, here, err := a.sessionOn(u)
	if err != nil {
		return u
	}
	party := &apppb.MessageParty{}
	if here {
		err = a.srv.Update(ctx, func(tx state.Tx) error {
			var err error
			party, err = a.party(tx, p.Session.String())
			return err
		})
	} else {
		ctx, cancel := context.WithTimeout(ctx, partyTimeout)
		defer cancel()
		var cl *state.Client
		var b []byte
		if a.Nodes == nil {
			err = errors.New("this Node reaches no other")
		} else if cl, err = a.Nodes.Client(ctx, keywire.NodeID(p.Node)); err == nil {
			if b, err = cl.Query(ctx, partyQuery, partyArgs(p.Session.String())); err == nil {
				err = proto.Unmarshal(b, party)
			}
		}
	}
	title := "an untitled session"
	if err == nil && party.GetTitle() != "" {
		title = fmt.Sprintf("%q", party.GetTitle())
	}
	var where []string
	if party.GetProject() != "" {
		where = append(where, party.GetProject())
	}
	if !here {
		where = append(where, "on "+a.nodeName(keywire.NodeID(p.Node)))
	}
	if len(where) == 0 {
		return title
	}
	return title + " (" + strings.Join(where, ", ") + ")"
}

// changeSummary says what args change of a session, as a consent request says.
func changeSummary(in updateArgs) string {
	var out []string
	add := func(name string, v *string, empty string) {
		switch {
		case v == nil:
		case *v == "":
			out = append(out, name+" to "+empty)
		default:
			out = append(out, fmt.Sprintf("%s to %q", name, *v))
		}
	}
	add("parent", in.Parent, "no parent")
	add("title", in.Title, `""`)
	add("provider", in.Provider, "the agent's own")
	add("model", in.Model, "the default")
	add("claude_auto_memory", in.ClaudeAutoMemory, "the default")
	add("effort", in.Effort, "the default")
	add("permission", in.Permission, `""`)
	if len(out) == 0 {
		return ""
	}
	return ": " + strings.Join(out, ", ")
}
