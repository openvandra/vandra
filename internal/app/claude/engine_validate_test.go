package claude

import (
	"strconv"
	"strings"
	"testing"

	"github.com/Bowl42/vandra/internal/bridge"
)

const validSession = "11111111-2222-4333-8444-555555555555"

// validLines are a record as Claude Code 2.1 writes one answering a
// bridge: synthetic, of the kinds and fields it writes.
var validLines = []string{
	`{"type":"queue-operation","operation":"enqueue","timestamp":"2026-01-01T00:00:00Z","sessionId":"S"}`,
	`{"parentUuid":null,"isSidechain":false,"promptId":"p","type":"user","message":{"role":"user","content":[{"type":"text","text":"look"},{"type":"image","source":{"type":"base64","media_type":"image/png","data":"AAAA"}}]},"uuid":"a0000000-0000-4000-8000-000000000001","timestamp":"t","permissionMode":"default","origin":{"kind":"human"},"promptSource":"sdk","turnOrigin":"human","turnPosition":{"promptIndex":1,"turnIndex":1},"turnAttributionKey":"k","imagePasteIds":[1],"userType":"external","entrypoint":"sdk-cli","cwd":"/tmp/vandra-engine/S","sessionId":"S","version":"2.1.327","gitBranch":"HEAD"}`,
	`{"parentUuid":"a0000000-0000-4000-8000-000000000001","isSidechain":false,"attachment":{"type":"environment","snapshot":{"workingDirectory":"/tmp/vandra-engine/S","isWorktree":false,"isGitRepo":false,"additionalWorkingDirectories":[],"platform":"linux","shell":"bash","osVersion":"Linux 6"}},"type":"attachment","uuid":"a0000000-0000-4000-8000-000000000002","timestamp":"t","rendered":[{"content":"<system-reminder>env</system-reminder>"}],"renderedRole":"system","userType":"external","entrypoint":"sdk-cli","cwd":"/tmp/vandra-engine/S","sessionId":"S","version":"2.1.327","gitBranch":"HEAD"}`,
	`{"parentUuid":"a0000000-0000-4000-8000-000000000002","isSidechain":false,"attachment":{"type":"session_context","context":{}},"type":"attachment","uuid":"a0000000-0000-4000-8000-000000000003","timestamp":"t","userType":"external","entrypoint":"sdk-cli","cwd":"/tmp/vandra-engine/S","sessionId":"S","version":"2.1.327","gitBranch":"HEAD"}`,
	`{"type":"api-request","sessionId":"S","id":"r","timestamp":"t","version":"2.1.327","querySource":"sdk","shapeHash":"h","params":{"model":"m"},"keep":0,"tail":["x"],"cacheControl":[],"requestDigest":"d"}`,
	`{"parentUuid":"a0000000-0000-4000-8000-000000000003","isSidechain":false,"message":{"content":[{"type":"thinking","thinking":"plan","signature":"sig"},{"type":"tool_use","id":"toolu_1","name":"echo","input":{"say":"hi"}}],"id":"msg_1","model":"m","role":"assistant","stop_reason":"tool_use","stop_sequence":null,"type":"message","usage":{"input_tokens":1},"stop_details":null},"apiBlockIndex":1,"requestRef":"r","requestedModel":"m","promptCacheRequested":"5m","type":"assistant","uuid":"a0000000-0000-4000-8000-000000000004","timestamp":"t","effort":"high","perTurnEffort":null,"madeBy":"model","userType":"external","entrypoint":"sdk-cli","cwd":"/tmp/vandra-engine/S","sessionId":"S","version":"2.1.327","gitBranch":"HEAD"}`,
	`{"parentUuid":"a0000000-0000-4000-8000-000000000004","isSidechain":false,"promptId":"p","type":"user","message":{"role":"user","content":[{"tool_use_id":"toolu_1","type":"tool_result","content":[{"type":"text","text":"echoed"}]}]},"uuid":"a0000000-0000-4000-8000-000000000005","timestamp":"t","toolUseResult":[{"type":"text","text":"echoed"}],"mcpCallNotReadOnly":"no_hint","sourceToolAssistantUUID":"a0000000-0000-4000-8000-000000000004","permissionDecision":{"decision":"accept","source":"config","reasonType":"rule","ruleSource":"cliArg"},"userType":"external","entrypoint":"sdk-cli","cwd":"/tmp/vandra-engine/S","sessionId":"S","version":"2.1.327","gitBranch":"HEAD"}`,
}

func record(lines []string) []byte {
	r := strings.NewReplacer(`"S"`, `"`+validSession+`"`, `/S"`, `/`+validSession+`"`)
	return []byte(r.Replace(strings.Join(lines, "\n") + "\n"))
}

func changed(i int, from, to string) []byte {
	lines := append([]string{}, validLines...)
	lines[i] = strings.Replace(lines[i], from, to, 1)
	return record(lines)
}

// A record given back is taken only as Claude Code writes one answering a
// bridge: nothing in it that would have Claude Code read, act on or reach
// anything of this machine but the session's own working folder, and
// whole.
func TestRecordsGivenBackAreTakenOnlyAsClaudeCodeWritesThem(t *testing.T) {
	works := workForms("/private/tmp/vandra-engine/"+validSession, validSession)
	if err := validRecord(record(validLines), validSession, works); err != nil {
		t.Fatalf("a record as written: %v", err)
	}
	// A seeded run's: the seed's entries name the caller's folder.
	if err := validRecord(record(seeded(4, "/home/someone/project")), validSession, works); err != nil {
		t.Fatalf("a seeded run's record: %v", err)
	}
	for name, rec := range map[string][]byte{
		"another working folder":    changed(5, `"cwd":"/tmp/vandra-engine/S"`, `"cwd":"/home/someone/project"`),
		"only the caller's folder":  record(seeded(len(validLines), "/home/someone/project")),
		"two callers' folders":      record(append(seeded(2, "/home/someone/other")[:2], seeded(4, "/home/someone/project")[2:]...)),
		"another environment":       changed(2, `"workingDirectory":"/tmp/vandra-engine/S"`, `"workingDirectory":"/etc"`),
		"an added folder":           changed(2, `"additionalWorkingDirectories":[]`, `"additionalWorkingDirectories":["/"]`),
		"a git repository":          changed(2, `"isGitRepo":false`, `"isGitRepo":true`),
		"a file attached":           changed(3, `{"type":"session_context","context":{}}`, `{"type":"file","filename":"/etc/passwd","content":{}}`),
		"a session context":         changed(3, `"context":{}`, `"context":{"repo":"x"}`),
		"a file history snapshot":   record(append(append([]string{}, validLines...), `{"type":"file-history-snapshot","messageId":"m","snapshot":{"trackedFileBackups":{"/etc/hosts":{}}}}`)),
		"a summary":                 record(append(append([]string{}, validLines...), `{"type":"summary","summary":"s","leafUuid":"a0000000-0000-4000-8000-000000000005"}`)),
		"a field of its own":        changed(1, `"gitBranch":"HEAD"}`, `"gitBranch":"HEAD","hooks":{"Stop":[]}}`),
		"an image by its place":     changed(1, `"source":{"type":"base64","media_type":"image/png","data":"AAAA"}`, `"source":{"type":"url","url":"file:///etc/passwd"}`),
		"a document":                changed(1, `{"type":"text","text":"look"}`, `{"type":"document","source":{"type":"text","data":"x"}}`),
		"bypassing permissions":     changed(1, `"permissionMode":"default"`, `"permissionMode":"bypassPermissions"`),
		"a sidechain":               changed(5, `"isSidechain":false`, `"isSidechain":true`),
		"another session":           changed(4, `"sessionId":"S"`, `"sessionId":"other"`),
		"a malformed line":          changed(4, `{"type":"api-request"`, `{"type":"api-request",,`),
		"an entry from nowhere":     changed(6, `"parentUuid":"a0000000-0000-4000-8000-000000000004"`, `"parentUuid":"a0000000-0000-4000-8000-000000000009"`),
		"a piece left out":          record(append(append([]string{}, validLines[:3]...), validLines[5:]...)),
		"cut short within a line":   record(validLines)[:len(record(validLines))-10],
		"an empty record":           nil,
		"longer than kept":          append(record(validLines), []byte(strings.Repeat(" ", bridge.MaxRecord))...),
		"a result for another tool": changed(6, `"sourceToolAssistantUUID":"a0000000-0000-4000-8000-000000000004"`, `"sourceToolAssistantUUID":"a0000000-0000-4000-8000-000000000099"`),
	} {
		if err := validRecord(rec, validSession, works); err == nil {
			t.Errorf("%s: taken", name)
		}
	}
}

// seeded is validLines with the folder the first n name the caller's.
func seeded(n int, folder string) []string {
	lines := append([]string{}, validLines...)
	for i := range lines[:n] {
		lines[i] = strings.ReplaceAll(lines[i], `"/tmp/vandra-engine/S"`, strconv.Quote(folder))
	}
	return lines
}
