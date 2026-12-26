package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"runtime"
	"slices"
	"strings"
	"time"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/app/internal/uri"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

const watchNext = "End your turn now; this watch wakes you. Do not poll, sleep or start a Monitor for the same thing."

func watchSpec(q *apppb.WatchSession, now time.Time) (*sessionWatch, error) {
	w := &sessionWatch{
		Name: strings.TrimSpace(q.GetName()), Attention: strings.TrimSpace(q.GetAttention()),
		Hold: q.GetHold(), Created: now, Next: now, MaxFires: 1,
		Expires: now.Add(time.Duration(cmp.Or(q.GetExpiresS(), 86400)) * time.Second),
	}
	switch {
	case w.Name == "" || len(w.Name) > 120 || strings.ContainsAny(w.Name, "\r\n\x00"):
		return nil, invalid("name must be one line of 1 to 120 bytes")
	case len(w.Attention) > maxTitle || strings.ContainsAny(w.Attention, "\r\n\x00"):
		return nil, invalid("attention must be one line of at most 200 bytes")
	case q.GetExpiresS() > 604800:
		return nil, invalid("expires_s must be at most 604800")
	case q.GetMaxFires() > 20 || !q.GetRepeat() && q.GetMaxFires() > 1:
		return nil, invalid("max_fires requires repeat and is at most 20")
	}
	switch source := q.GetSource().(type) {
	case *apppb.WatchSession_Timer:
		timer := source.Timer
		w.Mode, w.Next = "timer", time.UnixMilli(timer.GetAtMs())
		w.Prompt = timer.GetPrompt()
		switch {
		case !w.Next.After(now) || w.Next.After(w.Expires):
			return nil, invalid("a timer must be in the future, at or before expiry")
		case len(w.Prompt) > watchOutputBytes || strings.ContainsRune(w.Prompt, 0):
			return nil, invalid("timer prompt must fit in 4096 bytes with no NUL")
		case timer.GetNewSession() && (!q.GetRepeat() || strings.TrimSpace(w.Prompt) == ""):
			return nil, invalid("timer new_session requires repeat and a prompt")
		case !q.GetRepeat() && (timer.GetEveryS() != 0 || timer.GetDailyZone() != ""):
			return nil, invalid("timer every_s and daily_zone require repeat")
		case q.GetRepeat():
			if timer.GetNewSession() {
				w.Child = &scheduledChild{}
			}
			if err := w.setSchedule(timer, q.GetMaxFires()); err != nil {
				return nil, err
			}
		}
	case *apppb.WatchSession_Command:
		if err := w.setCommand(source.Command, q.GetRepeat(), q.GetMaxFires()); err != nil {
			return nil, err
		}
	default:
		return nil, invalid("pass a timer or a command")
	}
	return w, nil
}

func (w *sessionWatch) setCommand(c *apppb.WatchCommand, repeat bool, fires uint32) error {
	w.Mode, w.Until = cmp.Or(c.GetMode(), "poll"), cmp.Or(c.GetUntil(), "success")
	if (len(c.GetArgv()) == 0) == (c.GetShell() == "") {
		return invalid("pass exactly one of argv or shell")
	}
	w.Argv = c.GetArgv()
	if c.GetShell() != "" {
		w.Argv = []string{"sh", "-c", c.GetShell()}
		if runtime.GOOS == "windows" {
			w.Argv = []string{"cmd.exe", "/d", "/s", "/c", c.GetShell()}
		}
	}
	if len(w.Argv) > 64 || w.Argv[0] == "" {
		return invalid("argv requires a program and at most 64 arguments")
	}
	n := 0
	for _, arg := range w.Argv {
		n += len(arg) + 1
		if n > 8<<10 || strings.ContainsRune(arg, 0) {
			return invalid("the command must fit in 8192 bytes with no NUL")
		}
	}
	if len(c.GetSecretEnv()) > maxSecretFields {
		return invalid("secret_env supports at most 8 values")
	}
	w.Secrets = len(c.GetSecretEnv()) > 0
	switch w.Mode {
	case "wait":
		if c.GetFirstOutputS() > 30 || c.GetEveryS() != 0 || c.GetRunTimeoutS() != 0 || c.GetUntil() != "" || repeat {
			return invalid("wait is one-shot, with only first_output_s up to 30")
		}
	case "poll":
		if c.GetFirstOutputS() != 0 || c.GetEveryS() > 86400 || c.GetEveryS() > 0 && c.GetEveryS() < 15 || c.GetRunTimeoutS() > 3600 {
			return invalid("poll runs every 15 to 86400 seconds, with a timeout of at most 3600 seconds")
		}
		if w.Until != "success" && w.Until != "change" && w.Until != "exit" {
			return invalid("until must be success, change or exit")
		}
		w.Every = time.Duration(cmp.Or(c.GetEveryS(), 60)) * time.Second
		w.Timeout = time.Duration(cmp.Or(c.GetRunTimeoutS(), 60)) * time.Second
		if repeat {
			w.MaxFires = int(cmp.Or(fires, 20))
		}
	default:
		return invalid("command mode must be poll or wait")
	}
	return nil
}

func (a *App) watchTool(ctx context.Context, id string, ask asker, args json.RawMessage) (string, error) {
	var q apppb.WatchSession
	if err := toolRequest("session_watch", args, &q); err != nil {
		return "", err
	}
	if err := a.ownWatchSession(id, q.GetSessionId()); err != nil {
		return "", err
	}
	q.SessionId = id
	w, err := watchSpec(&q, time.Now())
	if err != nil {
		return "", err
	}
	first := time.Duration(q.GetCommand().GetFirstOutputS()) * time.Second
	if first > 0 {
		ch := make(chan string, 1)
		w.ID = uri.NewID().String()
		defer a.watchFirst.Delete(w.ID)
		return a.watchWithFirstOutput(ctx, ask, &q, w, ch, first)
	}
	return a.watchWithFirstOutput(ctx, ask, &q, w, nil, 0)
}

func (a *App) watchWithFirstOutput(ctx context.Context, ask asker, q *apppb.WatchSession, w *sessionWatch, ch chan string, first time.Duration) (string, error) {
	var out *apppb.WatchCreated
	create := func(c starter) (string, error) {
		err := a.srv.Update(ctx, func(tx state.Tx) error {
			var err error
			out, err = a.createWatch(tx, q, w, true, c.approved, c.cwd)
			if err == nil && ch != nil {
				a.watchFirst.Store(w.ID, ch)
			}
			return err
		})
		return "", err
	}
	if w.Mode == "timer" && w.Child == nil {
		if _, err := create(starter{}); err != nil {
			return "", err
		}
	} else {
		c, err := a.callerOf(ctx, q.GetSessionId())
		if err != nil {
			return "", err
		}
		target, _, err := a.sessionOn(c.uri)
		if err != nil {
			return "", err
		}
		what := "run a command for"
		var consent any = watchConsent{Command: w.Argv, Cwd: c.cwd, Every: int64(w.Every / time.Second), Expires: w.Expires.Format(time.RFC3339), Mode: w.Mode, Env: slices.Sorted(maps.Keys(q.GetCommand().GetSecretEnv()))}
		if w.Child != nil {
			what = "schedule new child sessions for"
			consent = childConsent{Child: w.Child, Name: w.Name, Timer: q.GetTimer(), MaxFires: w.MaxFires, Expires: w.Expires.Format(time.RFC3339)}
		}
		if _, err := a.withConsentInput(ctx, ask, c, "session_watch", target, what, "", consent, 64<<10, create); err != nil {
			return "", err
		}
	}
	if ch != nil {
		t := time.NewTimer(first)
		defer t.Stop()
		select {
		case out.FirstOutput = <-ch:
		case <-t.C:
		case <-ctx.Done():
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), endTimeout)
			defer cancel()
			err := a.srv.Update(cleanup, func(tx state.Tx) error {
				s, err := loadSession(tx, w.Session)
				if isNotFound(err) {
					return nil
				}
				if err != nil {
					return err
				}
				return a.cancelWatch(tx, s, w.ID)
			})
			return "", errors.Join(ctx.Err(), err)
		}
	}
	b, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(out)
	return string(b), err
}

type watchConsent struct {
	Command []string `json:"argv"`
	Cwd     string   `json:"cwd"`
	Every   int64    `json:"interval_seconds"`
	Expires string   `json:"expires_at"`
	Mode    string   `json:"mode"`
	Env     []string `json:"secret_env,omitempty"`
}

func (a *App) ownWatchSession(own, named string) error {
	if named != "" && named != own && named != a.sessionURI(own) {
		return invalid("a session can only use its own watches: omit session_id")
	}
	return nil
}

func (a *App) createWatch(tx state.Tx, q *apppb.WatchSession, w *sessionWatch, agentCall, approved bool, approvedCwd string) (*apppb.WatchCreated, error) {
	s, err := loadSession(tx, q.GetSessionId())
	if err != nil {
		return nil, err
	}
	if s.GetUnlisted() || s.GetElsewhere() != nil {
		return nil, invalid("the session is archived or running elsewhere")
	}
	if err := a.mayRun(tx, s, apppb.AgentUse_AGENT_USE_SCHEDULED); err != nil {
		return nil, err
	}
	if w.Mode == "wait" && a.TerminalHolds == "" {
		return nil, refused("unavailable", "this Node does not hold commands")
	}
	if w.Child != nil {
		if _, err := a.checkScheduledChild(tx, s, w.Child); err != nil {
			return nil, err
		}
		if agentCall && !approved {
			return nil, &state.Rejection{Code: notStarted, Message: "scheduling new child sessions needs consent"}
		}
	}
	if agentCall && w.Mode != "timer" {
		agent := a.agent(s.Agent)
		if agent == nil {
			return nil, refused("unavailable", "the session's agent is unavailable")
		}
		level := risk(agent, s.GetPermission())
		// A command can leave the agent's own permission enforcement.
		if level == apppb.PermissionRisk_PERMISSION_RISK_READ_ONLY {
			return nil, forbidden()
		}
		if approved && approvedCwd != s.Cwd {
			return nil, invalid("the session directory changed while consent was pending")
		}
		if !approved && level < apppb.PermissionRisk_PERMISSION_RISK_FULL {
			return nil, &state.Rejection{Code: notStarted, Message: "the watch needs consent"}
		}
	}
	ids, err := watchIDs(tx)
	if err != nil {
		return nil, err
	}
	if len(ids) >= a.watchRoom() {
		return nil, &state.Rejection{Code: "full", Message: "this Node keeps as many watches as it can"}
	}
	if !time.Now().Before(w.Expires) {
		return nil, invalid("the watch expired before it was created")
	}
	w.ID = cmp.Or(w.ID, uri.NewID().String())
	w.Session, w.Cwd = s.Id, s.Cwd
	if err := putWatchRow(tx, watchIndex, append(ids, w.ID)); err != nil {
		return nil, err
	}
	if err := saveWatch(tx, s, w); err != nil {
		return nil, err
	}
	if w.Attention != "" {
		if err := announceWatchAttention(tx, s, w.Attention, time.Now()); err != nil {
			return nil, err
		}
	}
	if w.Secrets {
		if err := a.keepWatchSecrets(tx, w, q.GetCommand().GetSecretEnv()); err != nil {
			return nil, err
		}
	}
	a.pokeWatches()
	next := watchNext
	if w.Child != nil {
		next = "End your turn now. Each run starts a new child session. This session will not be woken."
	}
	return &apppb.WatchCreated{Watch: w.view(), Status: "watching", Next: next}, nil
}

// announceWatchAttention limits device notifications across all sessions.
func announceWatchAttention(tx state.Tx, s *apppb.Session, attention string, now time.Time) error {
	last, _, err := readWatchRow[time.Time](tx, watchAttentionKey)
	if err != nil || now.Sub(last) < watchAttentionGap {
		return err
	}
	if err := putWatchRow(tx, watchAttentionKey, now); err != nil {
		return err
	}
	e := sessionEvent(s)
	e.Payload = &apppb.Event_WatchAttention{WatchAttention: &apppb.WatchAttention{Attention: attention}}
	_, err = emit(tx, e)
	return err
}

func (a *App) watchCmd(_ context.Context, c state.Call) error {
	var q apppb.WatchSession
	if err := proto.Unmarshal(c.Payload, &q); err != nil {
		return invalid("malformed watch")
	}
	if q.GetCommand().GetFirstOutputS() != 0 {
		return invalid("first_output_s is for session tools")
	}
	w, err := watchSpec(&q, time.Now())
	if err != nil {
		return err
	}
	out, err := a.createWatch(c.Tx, &q, w, false, true, "")
	if err != nil {
		return err
	}
	b, err := proto.Marshal(out)
	if err != nil {
		return err
	}
	return setCallResult(c, b)
}

func (a *App) unwatch(tx state.Tx, q *apppb.UnwatchSession) error {
	s, err := loadSession(tx, q.GetSessionId())
	if err != nil {
		return err
	}
	if !validID(q.GetId()) {
		return invalid("malformed watch id")
	}
	w, found, err := readWatchRow[sessionWatch](tx, q.GetId())
	if err != nil {
		return err
	}
	if !found || w.Session != s.Id {
		return &state.Rejection{Code: "not_found", Message: "no such watch in this session"}
	}
	return a.cancelWatch(tx, s, w.ID)
}

func (a *App) cancelWatch(tx state.Tx, s *apppb.Session, id string) error {
	if err := deleteWatch(tx, s, id); err != nil {
		return err
	}
	if err := removeQueuedWatches(tx, s.Id, id); err != nil {
		return err
	}
	a.pokeWatches()
	return saveSession(tx, s)
}

func (a *App) unwatchTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.UnwatchSession
	if err := toolRequest("session_unwatch", args, &q); err != nil {
		return "", err
	}
	if err := a.ownWatchSession(session, q.GetSessionId()); err != nil {
		return "", err
	}
	q.SessionId = session
	if err := a.srv.Update(ctx, func(tx state.Tx) error { return a.unwatch(tx, &q) }); err != nil {
		return "", err
	}
	return result(map[string]string{"status": "cancelled"})
}

func (a *App) listWatches(ctx context.Context, session string) (out *apppb.WatchList, err error) {
	err = a.srv.Update(ctx, func(tx state.Tx) error {
		s, err := loadSession(tx, session)
		if err == nil {
			out = &apppb.WatchList{Watches: s.Watches}
		}
		return err
	})
	return out, err
}

func (a *App) watchesTool(ctx context.Context, session string, args json.RawMessage) (string, error) {
	var q apppb.ListWatches
	if err := toolRequest("session_watches", args, &q); err != nil {
		return "", err
	}
	if err := a.ownWatchSession(session, q.GetSessionId()); err != nil {
		return "", err
	}
	out, err := a.listWatches(ctx, session)
	if err != nil {
		return "", err
	}
	b, err := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: true}.Marshal(out)
	return string(b), err
}

type watchLister struct{ a *App }

func (l watchLister) Query(ctx context.Context, _ keywire.Peer, args []byte) ([]byte, error) {
	var q apppb.ListWatches
	if err := proto.Unmarshal(args, &q); err != nil {
		return nil, invalid("malformed watch list")
	}
	out, err := l.a.listWatches(ctx, q.GetSessionId())
	if err != nil {
		return nil, err
	}
	return proto.Marshal(out)
}
