package claude

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Bowl42/vandra/internal/bridge"
)

// A record a caller gives back is resumed by this machine's Claude Code,
// which reads it as its own: so it is taken only as Claude Code writes one
// answering a bridge, with its own tools off. Every line is an entry of a
// kind and with fields such a run writes, each field of the form it
// writes; the only place one names is the session's working folder, the
// same on every machine; and each entry follows one before it. What the
// conversation says is the caller's to say, as any request is: only what
// Claude Code would act on, read or reach on this machine is checked.
// Anything else is refused, and the run starts anew.
//
// A caller's own Claude Code record, a seed a run forks, is checked
// alike, but for the folder it names: the caller's working folder, one
// alone throughout. A record kept of a seeded run opens with the seed's
// entries, naming that folder, and goes on in the session's own; it goes
// back only to the caller whose folder it names.

// field checks a field's value.
type field func(v *checking, raw json.RawMessage) error

// checking is a record being checked: the session it is of, the working
// folders it may name, and the entries so far.
type checking struct {
	session string
	works   []string
	uuids   map[string]bool
	// caller is the caller's own folder its entries name, "" before one
	// does; worked says one has named one of works since.
	caller string
	worked bool
	// The folders the entry being checked names: the caller's, works'.
	callers, workings bool
}

// validRecord tells why record is not one Claude Code writes answering a
// bridge in session, working in one of works, after the seed it forked,
// if any; nil where it is.
func validRecord(record []byte, session string, works []string) error {
	return check(record, session, works)
}

// validSeed tells why record is not a caller's own Claude Code record of
// session for a run to fork; nil where it is.
func validSeed(record []byte, session string) error {
	return check(record, session, nil)
}

func check(record []byte, session string, works []string) error {
	if len(record) > bridge.MaxRecord {
		return errors.New("longer than a record kept")
	}
	if len(record) == 0 || record[len(record)-1] != '\n' {
		return errors.New("not whole lines")
	}
	v := &checking{session: session, works: works, uuids: map[string]bool{}}
	n := 0
	for line := range bytes.Lines(record) {
		n++
		if err := v.entry(line); err != nil {
			return fmt.Errorf("line %d: %w", n, err)
		}
	}
	// A run's own record goes on past its seed.
	if works != nil && v.caller != "" && !v.worked {
		return errors.New("only the caller's folder")
	}
	return nil
}

// common are the fields of the entries of the conversation itself.
var common = map[string]field{
	"type": str, "uuid": uuid, "parentUuid": parent, "isSidechain": isFalse,
	"timestamp": str, "userType": str, "entrypoint": str, "cwd": work,
	"sessionId": ofSession, "version": str, "gitBranch": str,
	// A seed's, as a fork marks the entries it copies.
	"remoteSourced": boolean,
}

func with(m map[string]field, more map[string]field) map[string]field {
	out := make(map[string]field, len(m)+len(more))
	for k, f := range m {
		out[k] = f
	}
	for k, f := range more {
		out[k] = f
	}
	return out
}

// entries are the fields of each kind of entry.
var entries = map[string]map[string]field{
	"user": with(common, map[string]field{
		"promptId": str, "message": userMessage, "permissionMode": oneOf("default"),
		"origin": object(map[string]field{"kind": str}), "promptSource": str, "turnOrigin": str,
		"turnPosition":       object(map[string]field{"promptIndex": num, "turnIndex": num}),
		"turnAttributionKey": str, "imagePasteIds": listOf(num), "isMeta": boolean, "turnCompanion": boolean,
		"toolUseResult": either(str, listOf(resultBlock)), "mcpCallNotReadOnly": str, "sourceToolAssistantUUID": seen,
		"permissionDecision": object(map[string]field{"decision": str, "reasonType": str, "ruleSource": str, "source": str}),
	}),
	"assistant": with(common, map[string]field{
		"message": assistantMessage, "apiBlockIndex": num, "requestRef": str, "requestedModel": str,
		"promptCacheRequested": str, "effort": either(str, null), "perTurnEffort": either(str, null), "madeBy": str,
		"thinkingDisplay": str, "thinkingDurationMs": num, "toolInputStreamMs": num,
		"attributionMcpServer": str, "attributionMcpTool": str,
		// The session a seed's answer was asked in, as a fork marks it.
		"requestSessionId": uuid,
	}),
	"attachment": with(common, map[string]field{
		"attachment": anAttachment, "rendered": listOf(object(map[string]field{"content": str})), "renderedRole": str,
	}),
	"queue-operation": {"type": str, "operation": oneOf("enqueue", "dequeue", "remove", "popAll"), "timestamp": str, "sessionId": ofSession, "content": str},
	"atis-latch":      {"type": str, "atis": str, "sessionId": ofSession},
	"mode":            {"type": str, "mode": oneOf("normal"), "sessionId": ofSession},
	"tools-used":      {"type": str, "tools": listOf(str), "sessionId": ofSession},
	// What Claude Code sent the model, kept to send it alike again.
	"api-request-shape": {"type": str, "sessionId": ofSession, "shapeHash": str, "timestamp": str, "version": str, "shape": anything},
	"api-request-blob": {"type": str, "sessionId": ofSession, "hash": str, "message": object(map[string]field{
		"role": str, "content": either(str, listOf(userBlock)),
	})},
	"api-request": {
		"type": str, "sessionId": ofSession, "id": str, "timestamp": str, "version": str, "querySource": str,
		"shapeHash": str, "params": anything, "base": str, "keep": num, "tail": listOf(str), "cacheControl": anything, "requestDigest": str,
	},
}

// attachments are the fields of each kind of attachment such a run
// writes: of its environment, model, date and prompt, none naming a file.
var attachments = map[string]map[string]field{
	"environment": {"type": str, "snapshot": object(map[string]field{
		"workingDirectory": work, "isWorktree": isFalse, "isGitRepo": isFalse, "additionalWorkingDirectories": empty,
		"platform": str, "shell": str, "osVersion": str,
	})},
	"model":           {"type": str, "text": str, "identity": object(map[string]field{"modelId": str, "marketingName": either(str, null), "knowledgeCutoff": either(str, null)})},
	"session_context": {"type": str, "context": object(nil)},
	"date":            {"type": str, "date": str},
	"prompt_snapshot": {
		"type": str, "systemPrompt": listOf(str), "tools": anything, "cliPrefix": str, "reminderFold": boolean,
		"systemTurns": boolean, "toolChangeHeader": boolean, "inlineTools": boolean, "keptReminders": boolean,
		"echoWireToolInputs": boolean, "contextRendering": str,
	},
}

// blocks are the fields of each kind of content block, by who says it.
var (
	userBlocks = map[string]map[string]field{
		"text":        {"type": str, "text": str},
		"image":       {"type": str, "source": base64Source},
		"tool_result": {"type": str, "tool_use_id": str, "content": either(str, listOf(resultBlock)), "is_error": boolean},
	}
	resultBlocks = map[string]map[string]field{
		"text":  {"type": str, "text": str},
		"image": {"type": str, "source": base64Source},
	}
	assistantBlocks = map[string]map[string]field{
		"text":              {"type": str, "text": str},
		"thinking":          {"type": str, "thinking": str, "signature": str},
		"redacted_thinking": {"type": str, "data": str},
		"tool_use":          {"type": str, "id": str, "name": str, "input": anything},
	}
)

func (v *checking) entry(line []byte) error {
	var kind struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(line, &kind); err != nil {
		return errors.New("not an entry")
	}
	fields, ok := entries[kind.Type]
	if !ok {
		return fmt.Errorf("an entry of kind %q", kind.Type)
	}
	// Its parent is among those before it, its own id after.
	var ids struct {
		UUID string `json:"uuid"`
	}
	_ = json.Unmarshal(line, &ids)
	v.callers, v.workings = false, false
	if err := object(fields)(v, line); err != nil {
		return err
	}
	// The caller's folder only before the session's own.
	switch {
	case v.callers && (v.workings || v.worked):
		return errors.New("the caller's folder after the session's own")
	case v.workings:
		v.worked = true
	}
	if ids.UUID != "" {
		v.uuids[ids.UUID] = true
	}
	return nil
}

var (
	userMessage = object(map[string]field{"role": oneOf("user"), "content": either(str, listOf(userBlock))})
	// The model's message, as the model sent it.
	assistantMessage = object(map[string]field{
		"id": str, "model": str, "role": oneOf("assistant"), "type": oneOf("message"), "content": listOf(assistantBlock),
		"stop_reason": either(str, null), "stop_sequence": either(str, null), "stop_details": anything, "usage": anything,
		"container": anything, "context_management": anything,
	})
	userBlock      = blockOf(userBlocks)
	resultBlock    = blockOf(resultBlocks)
	assistantBlock = blockOf(assistantBlocks)
	// An image as its data, never as a place to fetch it from.
	base64Source = object(map[string]field{"type": oneOf("base64"), "media_type": str, "data": str})
)

func blockOf(kinds map[string]map[string]field) field {
	return func(v *checking, raw json.RawMessage) error {
		var kind struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &kind) != nil {
			return errors.New("not a block")
		}
		fields, ok := kinds[kind.Type]
		if !ok {
			return fmt.Errorf("a block of kind %q", kind.Type)
		}
		return object(fields)(v, raw)
	}
}

func anAttachment(v *checking, raw json.RawMessage) error {
	var kind struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &kind) != nil {
		return errors.New("not an attachment")
	}
	fields, ok := attachments[kind.Type]
	if !ok {
		return fmt.Errorf("an attachment of kind %q", kind.Type)
	}
	return object(fields)(v, raw)
}

// object is an object of fields alone, each as its own check says; nil
// fields is an empty object.
func object(fields map[string]field) field {
	return func(v *checking, raw json.RawMessage) error {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil || m == nil {
			return errors.New("not an object")
		}
		for k, value := range m {
			f, ok := fields[k]
			if !ok {
				return fmt.Errorf("a field %q", k)
			}
			if err := f(v, value); err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
		}
		return nil
	}
}

func listOf(each field) field {
	return func(v *checking, raw json.RawMessage) error {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || items == nil {
			return errors.New("not a list")
		}
		for _, it := range items {
			if err := each(v, it); err != nil {
				return err
			}
		}
		return nil
	}
}

func either(fs ...field) field {
	return func(v *checking, raw json.RawMessage) error {
		var err error
		for _, f := range fs {
			if err = f(v, raw); err == nil {
				return nil
			}
		}
		return err
	}
}

func oneOf(values ...string) field {
	return func(_ *checking, raw json.RawMessage) error {
		var s string
		if json.Unmarshal(raw, &s) != nil || !slices.Contains(values, s) {
			return fmt.Errorf("not one of %q", values)
		}
		return nil
	}
}

func str(_ *checking, raw json.RawMessage) error {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return errors.New("not a string")
	}
	return nil
}

func num(_ *checking, raw json.RawMessage) error {
	var n float64
	if json.Unmarshal(raw, &n) != nil {
		return errors.New("not a number")
	}
	return nil
}

func boolean(_ *checking, raw json.RawMessage) error {
	var b bool
	if json.Unmarshal(raw, &b) != nil {
		return errors.New("not a boolean")
	}
	return nil
}

func isFalse(_ *checking, raw json.RawMessage) error {
	if string(raw) != "false" {
		return errors.New("not false")
	}
	return nil
}

func null(_ *checking, raw json.RawMessage) error {
	if string(raw) != "null" {
		return errors.New("not null")
	}
	return nil
}

func empty(_ *checking, raw json.RawMessage) error {
	if string(bytes.TrimSpace(raw)) != "[]" {
		return errors.New("not empty")
	}
	return nil
}

// anything is content the model reads or Claude Code sends it, never a
// place on this machine.
func anything(_ *checking, raw json.RawMessage) error {
	if !json.Valid(raw) {
		return errors.New("not JSON")
	}
	return nil
}

func uuid(_ *checking, raw json.RawMessage) error {
	var s string
	if json.Unmarshal(raw, &s) != nil || !isUUID(s) {
		return errors.New("not an id")
	}
	return nil
}

// parent is an entry before this one, or none.
func parent(v *checking, raw json.RawMessage) error {
	if string(raw) == "null" {
		return nil
	}
	return seen(v, raw)
}

func seen(v *checking, raw json.RawMessage) error {
	var s string
	if json.Unmarshal(raw, &s) != nil || !v.uuids[s] {
		return errors.New("no entry before it")
	}
	return nil
}

func ofSession(v *checking, raw json.RawMessage) error {
	var s string
	if json.Unmarshal(raw, &s) != nil || s != v.session {
		return errors.New("another session's")
	}
	return nil
}

// work is the session's working folder, as one machine or another names
// it, or the caller's own, one alone.
func work(v *checking, raw json.RawMessage) error {
	var s string
	switch {
	case json.Unmarshal(raw, &s) != nil:
		return errors.New("not a string")
	case slices.Contains(v.works, s):
		v.workings = true
	case v.caller == "" && callerFolder(s):
		v.caller, v.callers = s, true
	case v.caller != "" && s == v.caller:
		v.callers = true
	default:
		return errors.New("a folder not the session's own")
	}
	return nil
}

// callerFolder tells whether s names a folder, as the caller's machine
// would, whole: from its root, a Unix or a Windows one, never up out of
// one, and in no characters but a name's.
func callerFolder(s string) bool {
	if !strings.HasPrefix(s, "/") && !windowsAbs(s) {
		return false
	}
	if strings.ContainsFunc(s, unicode.IsControl) || !utf8.ValidString(s) {
		return false
	}
	for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == '\\' }) {
		if part == ".." {
			return false
		}
	}
	return true
}

// windowsAbs tells whether s starts at a Windows drive's root, as C:\.
func windowsAbs(s string) bool {
	return len(s) >= 3 && (s[0]|0x20 >= 'a' && s[0]|0x20 <= 'z') && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}
