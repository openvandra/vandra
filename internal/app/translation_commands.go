package app

import (
	"errors"
	"strings"

	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

var errCommandReply = errors.New("translate into ordinary prose. Do not start the reply with a slash command, even after whitespace")

func (q *sessionQueue) newDraft(s *apppb.Session, text string) (*apppb.TranslationDraft, error) {
	settings := q.index.Translation
	if settings == nil || text == "" {
		return nil, nil
	}
	if strings.HasPrefix(text, "/") {
		command, err := reportedCommand(q.tx, q.session, s.Agent, text)
		if err != nil || command {
			return nil, err
		}
	}
	return draftTranslation(settings, text), nil
}

// Both validation and the final write check the actual command list.
// Agents can trim leading whitespace before interpreting a command.
func translatedCommand(tx state.Tx, id, text string) (bool, error) {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") {
		return false, nil
	}
	session, err := loadSession(tx, id)
	if err != nil {
		return false, err
	}
	return reportedCommand(tx, id, session.Agent, text)
}

// The session's list replaces the agent defaults, even when empty.
// A leading slash by itself says nothing about the agent's capabilities.
func reportedCommand(tx state.Tx, id, agentID, text string) (bool, error) {
	name := strings.Fields(text)[0][1:]
	raw, ok, err := tx.Get(commands, id)
	if err != nil {
		return false, err
	}
	var list []*apppb.Command
	if ok {
		var session apppb.SessionCommands
		if err = proto.Unmarshal(raw, &session); err != nil {
			return false, err
		}
		list = session.Commands
	} else {
		raw, _, err = tx.Get(agents, agentID)
		if err != nil {
			return false, err
		}
		var agent apppb.Agent
		if err = proto.Unmarshal(raw, &agent); err != nil {
			return false, err
		}
		list = agent.Commands
	}
	for _, cmd := range list {
		if cmd.Name == name {
			return true, nil
		}
	}
	return false, nil
}
