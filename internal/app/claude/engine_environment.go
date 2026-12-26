package claude

import (
	"bytes"
	"encoding/json"
	"maps"
)

// Claude Code requires a full baseline before it will accept updates.
// Omitting the directory also omits the git status. The platform is
// required, but only the requester can say which one the tools run on.
const requesterEnvironment = `{"type":"environment","snapshot":{"isWorktree":false,"isGitRepo":false,"additionalWorkingDirectories":[],"platform":"see requester context"}}`

// An unusable snapshot would make Claude Code announce the actual
// environment on resume. The private comparison must retain the actual
// git state, even when only an ancestor of the engine is a repository.
func validEngineSnapshot(s map[string]any) bool {
	work, _ := s["workingDirectory"].(string)
	platform, _ := s["platform"].(string)
	for _, key := range []string{"shell", "osVersion"} {
		if _, ok := s[key].(string); !ok && s[key] != nil {
			return false
		}
	}
	_, git := s["isGitRepo"].(bool)
	_, worktree := s["isWorktree"].(bool)
	dirs, ok := s["additionalWorkingDirectories"].([]any)
	return work != "" && platform != "" && git && worktree && ok && len(dirs) == 0
}

// Claude Code compares the last snapshot on resume, but renders only
// the fields listed in changes. An empty list keeps the comparison local.
func (o *opening) privateEnvironment(work string) json.RawMessage {
	snapshot := maps.Clone(o.snapshot)
	snapshot["workingDirectory"] = work
	b, _ := json.Marshal(map[string]any{"type": "environment", "snapshot": snapshot, "changes": []string{}})
	return b
}

func (w *transcriptWriter) seedEnvironment() {
	w.line(map[string]any{"type": "attachment", "attachment": json.RawMessage(requesterEnvironment)})
	w.line(map[string]any{"type": "attachment", "attachment": w.opening.privateEnvironment(w.work)})
	// Without a completed turn Claude Code adds "No response requested."
	// on resume. A virtual assistant ends the seed without a model message.
	w.entry("assistant", map[string]any{"isVirtual": true}, assistantMessage{
		ID: "msg_" + w.id("message")[:8], Type: "message", Role: "assistant", Model: "<synthetic>",
		Content: []any{saidText{Type: "text", Text: "No response requested."}},
	})
}

// resumeEnvironment keeps an authenticated prefix byte for byte, even
// when a restarted Exit has a new RAM directory. A fork shares its
// parent's workspace and can use the verified prefix directly.
func (o *opening) resumeEnvironment(data []byte, session, work string) []byte {
	var parent string
	var last json.RawMessage
	for line := range bytes.Lines(data) {
		var e struct {
			Type, UUID string
			Attachment json.RawMessage
		}
		if json.Unmarshal(line, &e) != nil {
			return nil
		}
		if e.UUID != "" {
			parent = e.UUID
		}
		if e.Type != "attachment" {
			continue
		}
		var att struct {
			Type    string
			Changes json.RawMessage
		}
		if json.Unmarshal(e.Attachment, &att) != nil {
			return nil
		}
		if att.Type != "environment" {
			continue
		}
		if last == nil {
			if string(e.Attachment) != requesterEnvironment {
				return nil
			}
		} else if string(att.Changes) != "[]" {
			return nil
		}
		last = e.Attachment
	}
	if last == nil || parent == "" {
		return nil
	}
	current := o.privateEnvironment(work)
	if bytes.Equal(last, current) {
		return data
	}
	w := transcriptWriter{transcriptOf: transcriptOf{session: session, work: work}, parent: parent, n: bytes.Count(data, []byte("\n"))}
	w.line(map[string]any{"type": "attachment", "attachment": current})
	return bytes.Join([][]byte{data, w.buf.Bytes()}, nil)
}
