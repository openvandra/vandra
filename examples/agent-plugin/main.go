// Command agent-plugin is an example agent plugin: an "agent" that repeats
// what it is told, word by word. It imports nothing of Vandra's, as a
// plugin in any language could; README.md walks through it, and
// proto/vandra/app/v1/agent_plugin.proto is the whole protocol.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"
)

// protocol is the version of the agent plugin protocol spoken here.
const protocol = 3

// wordDelay is the pause before each word of a reply.
const wordDelay = 80 * time.Millisecond

func main() {
	// Before it uses a program, the Node asks its version this way.
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("agent-plugin 0.1.0")
		return
	}
	// Standard output carries the protocol and nothing else. What is
	// logged goes to standard error, which the Node writes to its log.
	log.SetFlags(0)
	p := &plugin{}
	p.conn = newConn(os.Stdin, os.Stdout, p.handle)
	if err := p.conn.run(); err != nil {
		log.Fatal(err)
	}
}

type plugin struct {
	conn        *conn
	transcripts transcripts
}

// handle answers one call of the Node's. ctx ends when the Node gives the
// call up.
func (p *plugin) handle(ctx context.Context, id int64, method string, params json.RawMessage) (any, error) {
	if method == "initialize" {
		return p.initialize(params)
	}
	if p.transcripts.dir == "" {
		return nil, fmt.Errorf("not initialized")
	}
	switch method {
	case "turn":
		return empty{}, p.turn(ctx, params)
	case "transcript":
		var s session
		if err := json.Unmarshal(params, &s); err != nil {
			return nil, err
		}
		return map[string]any{"path": p.transcripts.path(s.native())}, nil
	case "read":
		return p.read(params)
	case "stream":
		return empty{}, p.stream(ctx, id, params)
	case "history":
		return p.history(params)
	case "detach":
		// This agent runs inside the plugin and ends with it, so there is
		// nothing to leave running for the next Node.
		return empty{}, nil
	}
	return nil, errNoMethod
}

type empty struct{}

// initialize takes the directory the plugin may keep files in, and answers
// what the plugin is. A plugin that offers more than the methods here names
// them in "capabilities"; the Node never calls what is not named.
func (p *plugin) initialize(params json.RawMessage) (any, error) {
	var in struct {
		Protocol int    `json:"protocol"`
		Dir      string `json:"dir"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, err
	}
	if in.Protocol != protocol {
		return nil, fmt.Errorf("the Node speaks protocol %d, this plugin %d", in.Protocol, protocol)
	}
	t, err := openTranscripts(in.Dir)
	if err != nil {
		return nil, err
	}
	p.transcripts = t
	return map[string]any{
		"protocol": protocol,
		"permissions": []any{map[string]any{
			"id": "default", "label": "Default", "description": "Only repeats what it is told",
			"risk": "PERMISSION_RISK_READ_ONLY",
		}},
	}, nil
}

// session is the part of PluginSessionRef this agent needs.
type session struct {
	ID     string `json:"id"`
	Cwd    string `json:"cwd"`
	Native string `json:"native"`
	// Rewinds counts how often the session was taken back; each time it
	// starts under a new name of the agent's.
	Rewinds int `json:"rewinds"`
}

// native is the agent's own name for the session: what it last told the
// Node with output/bind, or else the name it is about to give it.
func (s session) native() string {
	switch {
	case s.Native != "":
		return s.Native
	case s.Rewinds > 0:
		return fmt.Sprintf("%s-%d", s.ID, s.Rewinds)
	}
	return s.ID
}

// turn runs one turn and returns when it is over. While it runs, it reports
// to the Node under the call's "out".
func (p *plugin) turn(ctx context.Context, params json.RawMessage) error {
	var in struct {
		Out     string  `json:"out"`
		Session session `json:"session"`
		Prompt  struct {
			Text string `json:"text"`
		} `json:"prompt"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return err
	}
	native := in.Session.native()
	// Tell the Node the agent's name for the session before acting on it:
	// the Node gives it back with every later call for the session.
	if in.Session.Native == "" {
		if err := p.conn.call(ctx, "output/bind", map[string]any{"out": in.Out, "native": native}, nil); err != nil {
			return err
		}
	}
	asked := entry{ID: newID(), Role: "user", Text: in.Prompt.Text, Cwd: in.Session.Cwd}
	if err := p.transcripts.append(native, asked); err != nil {
		return err
	}

	// Items being written are shown live. Once written to the transcript
	// under the same id, they are read from there instead.
	reply := entry{ID: newID(), Role: "agent"}
	for i, word := range strings.Fields("You said: " + in.Prompt.Text) {
		select {
		case <-ctx.Done():
			return p.interrupted(ctx, native, reply)
		case <-time.After(wordDelay):
		}
		if i > 0 {
			reply.Text += " "
		}
		reply.Text += word
		live := map[string]any{"out": in.Out, "item": map[string]any{
			"id": reply.ID, "agent": map[string]any{"text": reply.Text},
		}}
		if err := p.conn.call(ctx, "output/live", live, nil); err != nil {
			if ctx.Err() != nil {
				return p.interrupted(ctx, native, reply)
			}
			return err
		}
	}
	return p.transcripts.append(native, reply)
}

// interrupted keeps what was said before the turn was stopped, and that it
// was stopped, so that the transcript reads as the person saw it.
func (p *plugin) interrupted(ctx context.Context, native string, reply entry) error {
	if reply.Text != "" {
		if err := p.transcripts.append(native, reply); err != nil {
			return err
		}
	}
	if err := p.transcripts.append(native, entry{ID: newID(), Role: "interruption"}); err != nil {
		return err
	}
	return context.Cause(ctx)
}
