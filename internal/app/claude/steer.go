package claude

import (
	"context"

	"github.com/Bowl42/vandra/internal/app"
	"github.com/Bowl42/vandra/internal/app/internal/apppb"
)

// takeSteers lets the turn listening to p take the user's words.
func (p *process) takeSteers() {
	p.mu.Lock()
	if p.sink != nil {
		p.sink.steers = true
	}
	p.mu.Unlock()
}

// Steer gives the turn s runs more of the user's words. Claude Code takes
// them between its steps, as words typed while it works; once it has
// answered they start a turn of their own, which the Node follows as one
// Claude Code began.
func (a *Agent) Steer(_ context.Context, s app.SessionRef, prompt app.Prompt) error {
	message, err := content(prompt)
	if err != nil {
		return err
	}
	a.mu.Lock()
	var p *process
	if cur := a.procs[s.ID]; cur != nil && cur.busy {
		p = cur.proc
	}
	a.mu.Unlock()
	if p == nil || !p.alive() {
		return app.ErrNoTurn
	}
	p.mu.Lock()
	taking := p.sink != nil && p.sink.steers
	p.mu.Unlock()
	if !taking {
		return app.ErrNoTurn
	}
	frame := userFrame(s.Native, message)
	if err := p.send(frame); err != nil {
		return err
	}
	p.showSteered(frame["uuid"].(string), prompt.Text)
	return nil
}

// showSteered shows the turn listening to p the words it was given, until
// Claude Code records them under the same id: it takes them only between
// its steps, which may be long after.
func (p *process) showSteered(id, text string) {
	if text == "" {
		return
	}
	item := &apppb.Item{Id: id, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: text, Steer: true}}}
	p.mu.Lock()
	sink := p.sink
	if sink != nil {
		sink.sending.Add(1)
	}
	p.mu.Unlock()
	if sink == nil {
		return
	}
	defer sink.sending.Done()
	select {
	case sink.frames <- frame{steered: item}:
	case <-sink.stop:
		// The turn ended first; Claude Code begins one of its own with them.
	}
}

// userFrame is a message from the user to Claude Code.
func userFrame(native string, message any) map[string]any {
	return map[string]any{
		"type":               "user",
		"uuid":               newID(),
		"session_id":         native,
		"parent_tool_use_id": nil,
		"message":            map[string]any{"role": "user", "content": message},
		// Claude Code counts only input of human origin as the user's own
		// turn, for thinking keywords, skills and queued input among others.
		"origin": map[string]any{"kind": "human"},
	}
}
