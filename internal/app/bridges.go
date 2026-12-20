package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	keywire "github.com/Bowl42/keywire/go"
	"github.com/Bowl42/keywire/go/state"
	"github.com/Bowl42/vandra/internal/apppb"
	"github.com/Bowl42/vandra/internal/bridge"
	"google.golang.org/protobuf/proto"
)

const (
	// bridgePath starts the path of a bridge's endpoints: /bridges/<provider>.
	bridgePath = "/bridges/"
	// maxBridgeBody bounds a request an agent sends a bridge.
	maxBridgeBody = 32 << 20
	// bridgeHeaderTimeout bounds an agent sending its request's head.
	bridgeHeaderTimeout = 30 * time.Second
)

// bridgeServer serves the bridges' endpoints to this Node's own agents, on
// loopback only: the main listener is also on the LAN and over HTTPS.
type bridgeServer struct {
	base string // http://127.0.0.1:<port>
	srv  *http.Server
}

// startBridges listens for the agents using bridges, on the port used last
// if it is free, so that agents a holder kept across a restart still
// reach it.
func (a *App) startBridges(ctx context.Context) error {
	if a.BridgesAddr == "" {
		return nil
	}
	a.turns.Go(func() { a.nativeLoop(ctx) })
	addr := "127.0.0.1:0"
	if b, err := os.ReadFile(a.BridgesAddr); err == nil {
		if h, p, err := net.SplitHostPort(strings.TrimSpace(string(b))); err == nil && h == "127.0.0.1" && p != "" {
			addr = net.JoinHostPort(h, p)
		}
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		l, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return fmt.Errorf("bridges: %w", err)
	}
	if err := writeFile(dirOf(a.BridgesAddr), a.BridgesAddr, []byte(l.Addr().String())); err != nil {
		_ = l.Close()
		return err
	}
	rs := &bridgeServer{base: "http://" + l.Addr().String()}
	rs.srv = &http.Server{ErrorLog: bridge.PrivateHTTPLog, Handler: http.HandlerFunc(a.serveBridge), ReadHeaderTimeout: bridgeHeaderTimeout,
		BaseContext: func(net.Listener) context.Context { return ctx }}
	a.bridges.Store(rs)
	go func() { _ = rs.srv.Serve(l) }()
	go func() {
		<-ctx.Done()
		_ = rs.srv.Close()
	}()
	return nil
}

func dirOf(path string) string {
	if i := strings.LastIndexAny(path, `/\`); i > 0 {
		return path[:i]
	}
	return "."
}

// bridgeBase is where an agent reaching provider id through dialect d
// finds it.
func (a *App) bridgeBase(id, d string) (string, error) {
	rs := a.bridges.Load()
	if rs == nil {
		return "", errors.New("this Node serves no bridges")
	}
	base := rs.base + bridgePath + id
	if strings.HasPrefix(d, "openai.") {
		// Codex and its kind add the rest after /v1.
		base += "/v1"
	}
	return base, nil
}

func newBridgeKey() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "vr-" + hex.EncodeToString(b)
}

func validNodeID(s string) bool {
	_, ok := parseNodeID(s)
	return ok
}

func parseNodeID(s string) (keywire.NodeID, bool) {
	var id keywire.NodeID
	b, err := hex.DecodeString(s)
	if err != nil || len(b) != len(id) {
		return id, false
	}
	copy(id[:], b)
	return id, true
}

func validAgentID(s string) bool {
	return s != "" && len(s) <= 32 && !strings.ContainsFunc(s, func(r rune) bool { return (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' })
}

// serveBridge answers an agent's request to a bridge: which bridge by the
// path, the agent shown to be one this Node gave it to by its key.
func (a *App) serveBridge(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, bridgePath)
	id, endpoint, _ := strings.Cut(rest, "/")
	if !ok || !validID(id) {
		http.NotFound(w, r)
		return
	}
	p, err := a.bridgeProvider(r.Context(), id)
	if err != nil {
		bridgeFailure(w, http.StatusUnauthorized, "authentication_error", "unknown bridge or key")
		return
	}
	session, known := a.bridgeCaller(p, r)
	if !known {
		bridgeFailure(w, http.StatusUnauthorized, "authentication_error", "unknown bridge or key")
		return
	}
	f, ok := frontFor("/"+endpoint, r)
	if !ok {
		http.NotFound(w, r)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, maxBridgeBody+1))
	if err != nil || len(body) > maxBridgeBody {
		bridgeFailure(w, http.StatusRequestEntityTooLarge, "invalid_request_error", "the request is too large")
		return
	}
	f.serve(w, r, body, func(ctx context.Context, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
		model := turn.GetModel()
		watch := bridgeWatch{began: time.Now()}
		err := a.answerBridge(ctx, p, session, turn, func(e *apppb.BridgeEvent) error {
			if n := e.GetUsage().GetContextWindow(); n > 0 {
				a.learnBridgeWindow(id, model, n)
			}
			watch.saw(e)
			err := send(e)
			if err != nil {
				watch.unsent = true
			}
			return err
		})
		watch.log(ctx, id, err)
		return err
	})
}

func bridgeFailure(w http.ResponseWriter, status int, kind, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":%q,"message":%q}}`, kind, msg)
}

func (a *App) bridgeProvider(ctx context.Context, id string) (*apppb.Provider, error) {
	var p *apppb.Provider
	err := a.update(ctx, func(tx state.Tx) error {
		var err error
		p, err = loadProvider(tx, id)
		return err
	})
	if err == nil && p.GetExitId() != "" && a.exitOff.Load() {
		return nil, exitUnavailable()
	}
	if err == nil && p.GetKind() != apppb.ProviderKind_PROVIDER_KIND_BRIDGE {
		err = errors.New("not a bridge")
	}
	return p, err
}

// answerBridge has bridge p's engine answer turn for session, "" for a
// caller outside one: this Node's own agent, or another Node's over the
// Network.
func (a *App) answerBridge(ctx context.Context, p *apppb.Provider, session string, turn *apppb.BridgeTurn, send func(*apppb.BridgeEvent) error) error {
	turn.Model = a.pickedName(ctx, p, session, turn.GetModel())
	if session != "" {
		if err := a.pickedEffort(ctx, session, turn); err != nil {
			return err
		}
		selected, err := a.routeBridge(ctx, p, session, turn)
		if errors.Is(err, errRouterBusy) {
			return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_BUSY, err.Error()))
		}
		if err != nil {
			return err
		}
		if selected != nil {
			p = selected.provider
			turn.Model = selected.model
			if err := a.srv.Update(ctx, func(tx state.Tx) error { return fitBridgeEffort(tx, p, turn) }); err != nil {
				return err
			}
		}
	}
	return a.answerNative(p, session, turn, send, func(turn *apppb.BridgeTurn, next func(*apppb.BridgeEvent) error) error {
		return a.answerBridgeTarget(ctx, p, session, turn, next, send)
	})
}

func (a *App) answerBridgeTarget(ctx context.Context, p *apppb.Provider, session string, turn *apppb.BridgeTurn, send, fallbackSend func(*apppb.BridgeEvent) error) error {
	open := &apppb.EngineOpen{Agent: p.GetEngine(), Provider: p.GetEngineProvider()}
	node, _ := parseNodeID(p.GetNode())
	if session != "" {
		open.Session = a.sessionURI(session)
		target := node
		if _, self := a.self(); p.GetExitId() != "" || node == self {
			target = keywire.NodeID{}
		}
		if use := a.usedBridge(session, p.GetNode(), p.GetEngine(), target); use != nil {
			if target != (keywire.NodeID{}) {
				defer a.finishBridge(use, target)
			}
			next := send
			send = func(e *apppb.BridgeEvent) error {
				if e.GetStop() == nil {
					return next(e)
				}
				if target != (keywire.NodeID{}) {
					a.renewAnswerOffer(ctx, session, use, target)
				}
				err := next(e)
				if err == nil && ctx.Err() == nil {
					a.mu.Lock()
					if a.bridgeUsers[session] == use {
						use.answered = target
					}
					a.mu.Unlock()
				}
				return err
			}
		}
	}
	caller := BridgeCaller{Session: open.GetSession()}
	if p.GetExitId() != "" {
		if a.exitOff.Load() {
			return exitUnavailable()
		}
		ctx, err := a.exitPrivacy(ctx, session, open)
		if err != nil {
			return err
		}
		originalTurn := turn
		originalSend := send
		answered := false
		send = func(event *apppb.BridgeEvent) error {
			if event.GetError() != nil {
				a.invalidateExitDiscovery(p.ExitId)
				if open.RequireProtection == 0 && !answered && event.GetError().GetKind() == apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED && session != "" {
					next, err := a.exitRouteFallback(ctx, session, p)
					if err != nil {
						return err
					}
					if next != nil {
						retry := proto.CloneOf(originalTurn)
						retry.Model = next.model
						return a.answerBridge(ctx, next.provider, session, retry, fallbackSend)
					}
				}
			} else {
				answered = true
			}
			return originalSend(event)
		}
		kp, err := a.exitKey(p.ExitId)
		if err != nil {
			a.invalidateExitDiscovery(p.ExitId)
			return err
		}
		open.Session = exitConversation(kp, "session", open.Session)
		turn = proto.CloneOf(turn)
		turn.Conversation = exitConversation(kp, "conversation", turn.Conversation)
		return a.answerThroughExit(ctx, p.ExitId, open, turn, send)
	}
	if a.Nodes != nil {
		_, self := a.Nodes.Self()
		if self != node {
			// A Node gone from the Network will not answer again: refused,
			// not busy, so that agents do not retry it.
			if _, ok := a.networkNodeName(node); !ok {
				return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, "the Node answering this bridge is no longer in this Network"))
			}
			return a.remoteBridge(ctx, node, open, turn, send)
		}
		caller.Node = self.String()
	}
	e, engine, err := a.engine(ctx, open.GetAgent(), open.GetProvider())
	var r *state.Rejection
	if errors.As(err, &r) {
		return send(bridgeEvent(apppb.BridgeErrorKind_BRIDGE_ERROR_KIND_REFUSED, r.Message))
	}
	if err != nil {
		return err
	}
	caller.Limits = a.bridgeLimits(open.GetAgent(), engine)
	return e.Serve(ctx, caller, engine, turn, send)
}

func bridgeEvent(kind apppb.BridgeErrorKind, msg string) *apppb.BridgeEvent {
	return &apppb.BridgeEvent{Kind: &apppb.BridgeEvent_Error{Error: &apppb.BridgeError{Kind: kind, Message: msg}}}
}

// bridgeEnded tells whether e ends an answer.
func bridgeEnded(e *apppb.BridgeEvent) bool {
	return e.GetStop() != nil || e.GetError() != nil || e.GetNativeNeeded() != nil
}
