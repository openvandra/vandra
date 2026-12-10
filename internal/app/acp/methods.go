package acp

import (
	"context"
	"fmt"
	"time"
)

// Initialize opens the conversation, saying who the client is: it offers
// the agent no files and no terminals.
func (c *Conn) Initialize(ctx context.Context, client Implementation) (InitializeResponse, error) {
	var out InitializeResponse
	err := c.Call(ctx, "initialize", InitializeRequest{
		ProtocolVersion: ProtocolVersion,
		ClientInfo:      &client,
	}, &out)
	return out, err
}

func (c *Conn) NewSession(ctx context.Context, cwd string, servers ...McpServer) (SessionSetup, error) {
	var out SessionSetup
	err := c.Call(ctx, "session/new", NewSessionRequest{Cwd: cwd, McpServers: append([]McpServer{}, servers...)}, &out)
	return out, err
}

// LoadSession loads session, the agent replaying it as session/update
// notifications, all of them handled before it returns. answered, if set,
// runs as the agent answers, before any update after the replay is
// handled: an agent may go on with a turn it was stopped in.
func (c *Conn) LoadSession(ctx context.Context, session, cwd string, answered func(), servers ...McpServer) (SessionSetup, error) {
	var out SessionSetup
	err := c.call(ctx, "session/load", LoadSessionRequest{SessionID: session, Cwd: cwd, McpServers: append([]McpServer{}, servers...)}, &out, answered)
	return out, err
}

// ResumeSession goes on with session without replaying it.
func (c *Conn) ResumeSession(ctx context.Context, session, cwd string, servers ...McpServer) (SessionSetup, error) {
	var out SessionSetup
	err := c.Call(ctx, "session/resume", LoadSessionRequest{SessionID: session, Cwd: cwd, McpServers: append([]McpServer{}, servers...)}, &out)
	return out, err
}

func (c *Conn) ListSessions(ctx context.Context, r ListSessionsRequest) (ListSessionsResponse, error) {
	var out ListSessionsResponse
	err := c.Call(ctx, "session/list", r, &out)
	return out, err
}

func (c *Conn) CloseSession(ctx context.Context, session string) error {
	return c.Call(ctx, "session/close", sessionRef{SessionID: session}, nil)
}

func (c *Conn) SetMode(ctx context.Context, session, mode string) error {
	return c.Call(ctx, "session/set_mode", setModeRequest{SessionID: session, ModeID: mode}, nil)
}

// SetConfigOption sets a select option, answering all the session's
// options as they are then.
func (c *Conn) SetConfigOption(ctx context.Context, session, id, value string) ([]ConfigOption, error) {
	var out setConfigResponse
	err := c.Call(ctx, "session/set_config_option", setConfigRequest{SessionID: session, ConfigID: id, Value: value}, &out)
	return out.ConfigOptions, err
}

// Cancel asks the agent to stop session's turn, and answers the
// session's permission requests still open as cancelled. An agent that
// does not take the cancel within cancelGrace is no longer spoken to: the
// connection ends.
func (c *Conn) Cancel(session string) error {
	c.cancelServing(session)
	ctx, stop := context.WithTimeout(context.Background(), cancelGrace)
	defer stop()
	err := c.Notify(ctx, "session/cancel", sessionRef{SessionID: session})
	if err != nil && ctx.Err() != nil {
		c.Close(fmt.Errorf("acp: the agent took no cancel: %w", err))
	}
	return err
}

// Prompt runs a turn, its updates going to the Handler, and returns once
// the agent ends it. When ctx ends first it cancels the turn and waits a
// little for the agent to end it, returning ctx's error with what the
// agent answered, if it did. The prompt is not sent once ctx has ended,
// and a cancel goes out only after it.
func (c *Conn) Prompt(ctx context.Context, r PromptRequest) (PromptResponse, error) {
	return c.PromptWith(ctx, r, nil)
}

// PromptWith is Prompt, calling onID with the JSON-RPC request ID before
// writing session/prompt. When ctx ends with ConnOptions.DetachErr, it
// returns that cause without sending session/cancel.
func (c *Conn) PromptWith(ctx context.Context, r PromptRequest, onID func(int64)) (PromptResponse, error) {
	defer c.begin(r.SessionID)()
	var out PromptResponse
	o, err := c.send(ctx, "session/prompt", r, nil, onID)
	if err != nil {
		if ctx.Err() != nil {
			if c.isDetach(ctx) {
				return out, context.Cause(ctx)
			}
			return out, ctx.Err()
		}
		return out, err
	}
	defer o.release()
	select {
	case a := <-o.ch:
		return out, a.decode("session/prompt", &out)
	case <-ctx.Done():
	}
	defer o.forget()
	if c.isDetach(ctx) {
		return PromptResponse{}, context.Cause(ctx)
	}
	if err := c.Cancel(r.SessionID); err != nil {
		return PromptResponse{}, ctx.Err()
	}
	select {
	case a := <-o.ch:
		if a.decode("session/prompt", &out) != nil {
			out = PromptResponse{}
		}
		return out, ctx.Err()
	case <-time.After(cancelGrace):
		return PromptResponse{}, ctx.Err()
	}
}
