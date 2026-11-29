package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// writeSession writes a synthetic transcript in cwd's project folder, last
// changed at the given time.
func writeSession(t *testing.T, projects, cwd, id string, at time.Time, lines ...string) string {
	t.Helper()
	dir := filepath.Join(projects, projectFolder(cwd))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func prompt(cwd, text string) string {
	return fmt.Sprintf(`{"type":"user","uuid":"u-%s","cwd":%q,"message":{"role":"user","content":%q}}`, text, cwd, text)
}

func TestHistoryListsTranscripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("its transcripts say Unix paths; the contract tests list a real one here")
	}
	projects := t.TempDir()
	a := &Agent{Projects: projects}
	base := time.Unix(1_700_000_000, 0)
	const (
		idA = "00000000-0000-4000-8000-00000000000a"
		idB = "00000000-0000-4000-8000-00000000000b"
		idC = "00000000-0000-4000-8000-00000000000c"
		idD = "00000000-0000-4000-8000-00000000000d"
	)
	meta := `{"type":"user","uuid":"m","isMeta":true,"cwd":"/w/a","gitBranch":"main","message":{"role":"user","content":"<caveat>"}}`
	writeSession(t, projects, "/w/a", idA, base, meta, prompt("/w/a", "first prompt"), prompt("/w/a", "later"))
	// A long session, titled by Claude Code near its end, on the branch it
	// was on last.
	filler := prompt("/w/b", strings.Repeat("x", peek))
	writeSession(t, projects, "/w/b", idB, base.Add(time.Hour), `{"type":"user","uuid":"u-hello","cwd":"/w/b","gitBranch":"early","message":{"role":"user","content":"hello"}}`, filler,
		`{"type":"ai-title","aiTitle":"Old title","sessionId":"b"}`, filler, `{"type":"system","uuid":"s1","gitBranch":"late"}`,
		`{"type":"custom-title","customTitle":"Named","sessionId":"b"}`, `{"type":"last-prompt","lastPrompt":"x"}`)
	// Skipped: a subagent's transcript, no cwd, a name that is no session id.
	writeSession(t, projects, "/w/c", idC, base.Add(2*time.Hour), `{"type":"user","uuid":"s","isSidechain":true,"cwd":"/w/c","message":{"content":"sub"}}`)
	writeSession(t, projects, "/w/c", "notes", base, prompt("/w/c", "x"))
	// Its title is without the paths of the images it mentioned.
	image := func(id, parent, path string) string {
		return fmt.Sprintf(`{"type":"attachment","uuid":%q,"parentUuid":%q,"attachment":{"type":"file","filename":%q,"content":{"type":"image","file":{"base64":"aGk="}}}}`, id, parent, path)
	}
	writeSession(t, projects, "/w/d", idD, base.Add(-time.Hour), prompt("/w/d", "@/x/a.png @/x/b.png compare @/x/c.png"),
		image("a1", "u-@/x/a.png @/x/b.png compare @/x/c.png", "/x/a.png"), image("a2", "a1", "/x/b.png"), image("a3", "elsewhere", "/x/c.png"))

	past, err := a.History(context.Background(), 10)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range past {
		got = append(got, fmt.Sprintf("%s %s %q %d %s", p.Native, p.Cwd, p.Title, p.Updated.Unix(), p.Branch))
	}
	want := []string{
		fmt.Sprintf("%s /w/b %q %d late", idB, "Named", base.Add(time.Hour).Unix()),
		fmt.Sprintf("%s /w/a %q %d main", idA, "first prompt", base.Unix()),
		fmt.Sprintf("%s /w/d %q %d ", idD, "compare @/x/c.png", base.Add(-time.Hour).Unix()),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("got\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if past, _ := a.History(context.Background(), 1); len(past) != 1 || past[0].Native != idB {
		t.Fatalf("limited: %v", past)
	}

	// A changed file is read again.
	writeSession(t, projects, "/w/b", idB, base.Add(3*time.Hour), prompt("/w/b", "rewritten"))
	if past, _ := a.History(context.Background(), 1); len(past) != 1 || past[0].Title != "rewritten" {
		t.Fatalf("after change: %v", past)
	}
}

func TestHistoryWithoutTranscripts(t *testing.T) {
	a := &Agent{Projects: filepath.Join(t.TempDir(), "missing")}
	if past, err := a.History(context.Background(), 10); err != nil || len(past) != 0 {
		t.Fatalf("%v, %v", past, err)
	}
}
