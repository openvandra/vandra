package app

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"golang.org/x/net/idna"
	"google.golang.org/protobuf/proto"
)

const (
	maxLinkTitle  = 200
	maxLinkReason = 2000
	maxLinkKey    = 128
	// linkWait is how long a link is offered unless the agent says;
	// minLinkWait and maxLinkWait bound what it may say.
	linkWait    = 10 * time.Minute
	minLinkWait = time.Second
	maxLinkWait = time.Hour
	// linkGap is the least time between two links of one session.
	linkGap = 15 * time.Second
)

// linkTool offers the user a link without holding the turn: request_link.
func (a *App) linkTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.OpenLinkPrompt
	if err := toolRequest("request_link", args, &q); err != nil {
		return "", err
	}
	op, err := linkOp(session, turnOf(ctx), CallOf(ctx), q.GetKey())
	if err != nil {
		return "", err
	}
	id, err := a.openLink(ctx, session, op, &q)
	if err != nil {
		return "", asRefusal(err)
	}
	return result(map[string]string{"prompt": id})
}

// linkOp is the key a link is opened under: the turn and the agent's tool
// call, since call ids are not unique across turns; for an agent that
// gives its calls no id, the key it names.
func linkOp(session, turn, call, key string) (string, error) {
	h := sha256.New()
	switch {
	case call != "" && turn != "":
		writeParts(h, "call", session, turn, call)
	case key != "" && len(key) <= maxLinkKey:
		writeParts(h, "key", session, key)
	case key != "":
		return "", errors.New("invalid: key must be at most 128 bytes")
	default:
		return "", errors.New("invalid: key required: this agent gives its tool calls no id, so name the request with key, the same if you send it again")
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeParts(h interface{ Write([]byte) (int, error) }, parts ...string) {
	var n [8]byte
	for _, p := range parts {
		binary.BigEndian.PutUint64(n[:], uint64(len(p)))
		_, _ = h.Write(n[:])
		_, _ = h.Write([]byte(p))
	}
}

func linkDigest(q *apppb.OpenLinkPrompt) []byte {
	h := sha256.New()
	writeParts(h, q.GetTitle(), q.GetUrl(), q.GetReason(), strconv.FormatUint(uint64(q.GetTimeoutS()), 10))
	return h.Sum(nil)
}

// linkPrompt checks q and makes its prompt, with how long it is offered.
func linkPrompt(q *apppb.OpenLinkPrompt) (*apppb.LinkPrompt, time.Duration, error) {
	title, reason := strings.TrimSpace(q.GetTitle()), strings.TrimSpace(q.GetReason())
	wait := linkWait
	if q.GetTimeoutS() != 0 {
		wait = time.Duration(q.GetTimeoutS()) * time.Second
	}
	switch {
	case title == "" || len(title) > maxLinkTitle || strings.ContainsAny(title, "\r\n"):
		return nil, 0, invalid("title must be one line of 1 to 200 bytes")
	case len(reason) > maxLinkReason:
		return nil, 0, invalid("reason must be at most 2000 bytes")
	case !webPage(q.GetUrl()):
		return nil, 0, invalid("url must be an http or https address of at most 2048 bytes")
	case wait < minLinkWait || wait > maxLinkWait:
		return nil, 0, invalid("timeout_s must be 1 to 3600")
	}
	host, err := linkHost(q.GetUrl())
	if err != nil {
		return nil, 0, err
	}
	return &apppb.LinkPrompt{Title: title, Reason: reason, Url: q.GetUrl(), Host: host}, wait, nil
}

// linkHost is the host a person is shown for u, written as a browser
// writes it, so that the link opened is the one shown: a name in ASCII,
// so that one in look-alike letters shows as what it is, and a port only
// if not its scheme's. A host a browser would write otherwise (an address
// not in its usual form, a name ending in a number) is refused.
func linkHost(u string) (string, error) {
	p, err := url.Parse(u)
	if err != nil {
		return "", invalid("url does not parse")
	}
	name := p.Hostname()
	if ip := net.ParseIP(name); ip != nil {
		v6 := strings.Contains(name, ":")
		if v6 && ip.To4() != nil || ip.String() != strings.ToLower(name) {
			return "", invalid("url's host must be an address as usually written")
		}
		if name = ip.String(); v6 {
			name = "[" + name + "]"
		}
	} else {
		if name, err = idna.Lookup.ToASCII(name); err != nil {
			return "", invalid("url's host is not a valid name")
		}
		if endsInNumber(name) {
			return "", invalid("url's host must be a name, or an address as usually written")
		}
	}
	if port := p.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		if err != nil || n == 0 {
			return "", invalid("url's port is not valid")
		}
		if n != map[string]uint64{"http": 80, "https": 443}[strings.ToLower(p.Scheme)] {
			name += ":" + strconv.FormatUint(n, 10)
		}
	}
	return name, nil
}

// endsInNumber says whether a browser reads name as an IPv4 address: its
// last label all digits, or 0x and hex digits.
func endsInNumber(name string) bool {
	labels := strings.Split(strings.TrimSuffix(name, "."), ".")
	last := labels[len(labels)-1]
	if hex, ok := strings.CutPrefix(strings.ToLower(last), "0x"); ok {
		return strings.Trim(hex, "0123456789abcdef") == ""
	}
	return last != "" && strings.Trim(last, "0123456789") == ""
}

// openLink opens a link prompt in session under op, or answers the prompt
// op already opened, open or closed, within promptKeyAge: the key is
// looked up before any rule, so a request sent again is never refused by
// its own first sending.
func (a *App) openLink(ctx context.Context, session, op string, q *apppb.OpenLinkPrompt) (string, error) {
	var id string
	err := a.updateFrom(ctx, a.sessionURI(session), func(tx state.Tx) error {
		now := a.promptNow()
		digest := linkDigest(q)
		var k promptKey
		found, err := loadLedgerRow(tx, promptKeyRows, op, &k)
		if err != nil {
			return err
		}
		// A key past its day is gone, whether or not the sweep has
		// removed it yet: the request is a new one.
		if found && k.young(now) {
			if string(k.Digest) != string(digest) {
				return &state.Rejection{Code: "op_conflict", Message: "this request was sent before with other arguments"}
			}
			id = k.Prompt
			return nil
		}
		link, wait, err := linkPrompt(q)
		if err != nil {
			return err
		}
		s, err := loadSession(tx, session)
		if err != nil {
			return err
		}
		if s.GetUnlisted() {
			return &state.Rejection{Code: "archived", Message: "the session is archived"}
		}
		var sp sessionPrompts
		var np nodePrompts
		if _, err := loadLedgerRow(tx, promptSessionRows, session, &sp); err != nil {
			return err
		}
		// Before the keys are pruned, as a Node offline for a day keeps
		// prompts open whose keys are past their age, and before the
		// Node's row is read, which closing changes.
		if err := a.expirePast(tx, s, &sp, now); err != nil {
			return err
		}
		sp.prune(now)
		if _, err := loadLedgerRow(tx, promptLedger, promptIndex, &np); err != nil {
			return err
		}
		np.prune(now)
		if err := linkRoom(tx, &sp, &np, now); err != nil {
			return err
		}
		id = uri.NewID().String()
		p := &apppb.Prompt{
			Id: id, SessionId: session, CreatedMs: now.UnixMilli(), ExpiresMs: now.Add(wait).UnixMilli(),
			Kind: &apppb.Prompt_Link{Link: link}, Turn: turnOf(ctx), Call: CallOf(ctx),
		}
		if err := putPrompt(tx, p); err != nil {
			return err
		}
		k = promptKey{Op: op, Session: session, Prompt: id, Digest: digest, Created: p.GetCreatedMs()}
		sp.Keys = append(sp.Keys, sessionKey{Prompt: id, Created: p.GetCreatedMs()})
		np.Keys = append(np.Keys, p.GetCreatedMs())
		np.Pending = append(np.Pending, pendingPrompt{Prompt: id, Expires: p.GetExpiresMs()})
		if err := saveLedgerRow(tx, promptKeyRows, op, &k); err != nil {
			return err
		}
		if err := saveLedgerRow(tx, promptSessionRows, session, &sp); err != nil {
			return err
		}
		if err := saveLedgerRow(tx, promptLedger, promptIndex, &np); err != nil {
			return err
		}
		s.PromptCount++
		if err := saveSession(tx, s); err != nil {
			return err
		}
		return promptOpened(tx, s, p)
	})
	if err == nil {
		a.pokePrompts()
	}
	return id, err
}

// expirePast closes as expired the prompts of s, whose keys of the day are
// sp, past their expiry at now that the sweep has not closed yet: one
// replaced is closed before its replacement opens, s counting it no more.
func (a *App) expirePast(tx state.Tx, s *apppb.Session, sp *sessionPrompts, now time.Time) error {
	for _, k := range sp.Keys {
		p, ok, err := loadPrompt(tx, k.Prompt)
		if err != nil {
			return err
		}
		if ok && p.GetClosed() == nil && p.GetExpiresMs() <= now.UnixMilli() {
			c := &apppb.PromptClosing{Outcome: apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED, AtMs: now.UnixMilli()}
			if _, err := a.closePrompt(tx, s, k.Prompt, c); err != nil {
				return err
			}
		}
	}
	return nil
}

// linkRoom refuses a new link at now that a rule forbids, for a session
// whose keys of the day are sp, none of them past its expiry and open
// (expirePast): one link of a session offered at once, linkGap between
// two, maxPendingPrompts on the Node, and the keys either the session or
// the Node may keep.
func linkRoom(tx state.Tx, sp *sessionPrompts, np *nodePrompts, now time.Time) error {
	var last int64
	for _, k := range sp.Keys {
		last = max(last, k.Created)
		p, ok, err := loadPrompt(tx, k.Prompt)
		if err != nil {
			return err
		}
		if ok && p.GetClosed() == nil {
			return &state.Rejection{Code: "link_pending", Message: "a link of this session is still offered; ask request_status about it"}
		}
	}
	switch {
	case now.UnixMilli()-last < linkGap.Milliseconds():
		return &state.Rejection{Code: "too_soon", Message: "links of one session are at least 15 seconds apart"}
	case np.pending(now) >= maxPendingPrompts:
		return &state.Rejection{Code: "too_many", Message: "this Node has too many prompts pending"}
	case len(sp.Keys) >= promptKeysPerSession:
		return &state.Rejection{Code: "ledger_full", Message: "this session opened its most links for a day"}
	case len(np.Keys) >= promptKeysPerNode:
		return &state.Rejection{Code: "ledger_full", Message: "this Node opened its most links for a day"}
	}
	return nil
}

// statusTool says what became of a prompt of session: request_status.
func (a *App) statusTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.ReadPromptStatus
	if err := toolRequest("request_status", args, &q); err != nil {
		return "", err
	}
	row, ok, err := a.srv.Get(ctx, promptRows, q.GetPrompt())
	if err != nil {
		return "", err
	}
	p := &apppb.Prompt{}
	if !ok || proto.Unmarshal(row.Data, p) != nil || p.GetSessionId() != session {
		return "", refused("not_found", "no prompt "+q.GetPrompt()+" of this conversation, or it closed more than an hour ago")
	}
	asRead(p, a.promptNow())
	out := map[string]any{"state": "pending", "expires_ms": p.GetExpiresMs()}
	if c := p.GetClosed(); c != nil {
		out = map[string]any{"state": "closed", "outcome": outcomeWord(c.GetOutcome()), "closed_ms": c.GetAtMs()}
		if c.GetAction() != "" {
			out["action"] = c.GetAction()
		}
		if c.GetReason() != apppb.PromptWithdrawal_PROMPT_WITHDRAWAL_UNSPECIFIED {
			out["reason"] = withdrawalWord(c.GetReason())
		}
	}
	return result(out)
}

func outcomeWord(o apppb.PromptOutcome) string {
	switch o {
	case apppb.PromptOutcome_PROMPT_OUTCOME_ANSWERED:
		return "answered"
	case apppb.PromptOutcome_PROMPT_OUTCOME_EXPIRED:
		return "expired"
	}
	return "withdrawn"
}

func withdrawalWord(r apppb.PromptWithdrawal) string {
	if r == apppb.PromptWithdrawal_PROMPT_WITHDRAWAL_ARCHIVED {
		return "archived"
	}
	return "superseded"
}
