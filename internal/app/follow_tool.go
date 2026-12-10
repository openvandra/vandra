package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/app/internal/uri"
	"github.com/Bowl42/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

const followDescription = `Follow another session as it works, given its uri (as for session_read): what it wrote since your last follow, and what it is writing now. Use it to watch a session you started or were pointed to, to see its progress or react to what it does, not only that its turn ended.
Returns its title, agent and node, turns: the transcript items written since cursor (user, assistant, tool calls and results, long ones cut), live: what it is writing now and has not finished (a reply being streamed, a running command's latest output, a retry of its model), running: whether a turn runs, and cursor: pass it to the next follow. Without cursor it starts from now: use session_read for what came before. With wait (seconds, at most 60) it waits until there is something new, then answers. If more is true, follow again at once for the rest. started_over says the session's conversation was rewritten since your cursor: turns start from its beginning.`

const followSchema = `{"type":"object","properties":{
"session":{"type":"string","description":"session uri"},
"cursor":{"type":"string","description":"cursor from a previous follow"},
"wait":{"type":"integer","minimum":0,"maximum":60,"description":"seconds to wait for something new"}},"required":["session"],"additionalProperties":false}`

func (a *App) followTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var in struct {
		Session, Cursor string
		Wait            int
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", errors.New("arguments: " + err.Error())
	}
	p, err := a.parseIn(in.Session, uri.KindSession)
	if err != nil {
		return "", readRefusal(err)
	}
	if p.String() == a.sessionURI(session) {
		return "", refused("self", "this is your own conversation")
	}
	if in.Wait < 0 || in.Wait > 60 {
		return "", refused("invalid", "wait must be between 0 and 60")
	}
	req := &apppb.FollowSession{Id: p.Session.String(), WaitMs: uint32(in.Wait) * 1000}
	if in.Cursor != "" && !parseFollowCursor(in.Cursor, req) {
		return "", refused("invalid", "cursor is not one from follow")
	}
	b, err := proto.Marshal(req)
	if err != nil {
		return "", err
	}
	name := "this Node"
	if a.local(p) {
		b, err = a.followSession(ctx, keywire.Peer{}, b)
	} else {
		node := keywire.NodeID(p.Node)
		name = a.nodeName(node)
		ctx, cancel := context.WithTimeout(ctx, time.Duration(in.Wait)*time.Second+readTimeout)
		defer cancel()
		if a.Nodes == nil {
			return "", refused("unavailable", "this Node cannot reach other Nodes")
		}
		var cl *state.Client
		cl, err = a.Nodes.Client(ctx, node)
		if err == nil {
			b, err = cl.CommandResult(ctx, [16]byte(uri.NewID()), followSessionCommand, b)
		}
		var failure *state.Failure
		if errors.As(err, &failure) && failure.Code != "timeout" {
			return "", refused(failure.Code, failure.Message)
		}
		if err != nil {
			return "", fmt.Errorf("the Node of %s cannot be reached now: %w", in.Session, err)
		}
	}
	if err != nil {
		return "", readRefusal(err)
	}
	var got apppb.SessionFollowed
	if err := proto.Unmarshal(b, &got); err != nil {
		return "", err
	}
	type turn struct {
		Role string `json:"role"`
		Text string `json:"text"`
	}
	turns := func(ts []*apppb.ReadTurn) []turn {
		out := []turn{}
		for _, t := range ts {
			out = append(out, turn{t.GetRole(), t.GetText()})
		}
		return out
	}
	return result(struct {
		URI         string `json:"uri"`
		Title       string `json:"title"`
		Agent       string `json:"agent"`
		Node        string `json:"node"`
		Running     bool   `json:"running"`
		Turns       []turn `json:"turns"`
		Live        []turn `json:"live"`
		LiveFull    bool   `json:"live_unavailable,omitempty"`
		More        bool   `json:"more,omitempty"`
		StartedOver bool   `json:"started_over,omitempty"`
		Cursor      string `json:"cursor"`
	}{
		URI: in.Session, Title: got.GetSession().GetTitle(), Agent: got.GetSession().GetAgent(), Node: name,
		Running: got.GetRunning(), Turns: turns(got.GetTurns()), Live: turns(got.GetLive()), LiveFull: got.GetLiveFull(),
		More: got.GetMore(), StartedOver: got.GetStartedOver(), Cursor: followCursor(&got),
	})
}

// followCursor puts where a follow left off in one string: the
// transcript's epoch and offset, then the live log's.
func followCursor(f *apppb.SessionFollowed) string {
	enc := base64.RawURLEncoding.EncodeToString
	return strings.Join([]string{enc(f.GetEpoch()), strconv.FormatUint(f.GetAfter(), 10), enc(f.GetLiveEpoch()), strconv.FormatUint(f.GetLiveHead(), 10)}, ".")
}

func parseFollowCursor(c string, req *apppb.FollowSession) bool {
	parts := strings.Split(c, ".")
	if len(parts) != 4 {
		return false
	}
	epoch, err1 := base64.RawURLEncoding.DecodeString(parts[0])
	after, err2 := strconv.ParseUint(parts[1], 10, 64)
	liveEpoch, err3 := base64.RawURLEncoding.DecodeString(parts[2])
	liveHead, err4 := strconv.ParseUint(parts[3], 10, 64)
	if err := errors.Join(err1, err2, err3, err4); err != nil || len(epoch) == 0 || len(epoch) > 32 || len(liveEpoch) > 32 {
		return false
	}
	req.Epoch, req.After, req.LiveEpoch, req.LiveHead = epoch, after, liveEpoch, liveHead
	return true
}
