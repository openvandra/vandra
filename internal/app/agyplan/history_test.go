package agyplan

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestConversationHistoryTable(t *testing.T) {
	text := `Saved conversations: 2 (total 2 MB)
ID                                    SIZE     MODIFIED          STATUS  TITLE
11111111-1111-1111-1111-111111111111  1.0 MB  2026-12-01 14:30  idle    Older title
22222222-2222-2222-2222-222222222222  1.0 MB  2026-12-02 14:30  active  Recent title
`
	got, err := parseHistory(text, 1)
	if err != nil || len(got) != 1 || got[0].Title != "Recent title" {
		t.Fatalf("history: %v %v", got, err)
	}
	if _, err := parseHistory("unexpected output", 1); err == nil {
		t.Fatal("invalid output accepted")
	}
	if got, err := parseHistory("No saved conversations found.\n", 1); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
}

func TestHistoryCommandBounds(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\n[ \"$*\" = \"conversations list --limit 0\" ] || exit 2\nprintf 'No saved conversations found.\\n'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := History(t.Context(), path, "", []string{"PATH=/usr/bin:/bin"}, 1)
	if err != nil || len(got) != 0 {
		t.Fatalf("command: %v %v", got, err)
	}
	if _, err := History(t.Context(), "missing-program", "", nil, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nwhile :; do printf '"+strings.Repeat("x", 4096)+"'; done\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := History(t.Context(), path, "", nil, 1); err == nil {
		t.Fatal("output flood accepted")
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\nsleep 60\n"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := History(ctx, path, "", nil, 1); err == nil {
		t.Fatal("cancellation ignored")
	}
}

func TestHistoryStreamsLargeTables(t *testing.T) {
	table := historyTable{limit: 1}
	_, _ = table.Write([]byte("ID SIZE MODIFIED STATUS TITLE\n"))
	row := "11111111-1111-1111-1111-111111111111  1.0 MB  2026-12-01 14:30  idle  " + strings.Repeat("x", 1000) + "\n"
	for range 1000 {
		if _, err := table.Write([]byte(row)); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = table.Write([]byte("22222222-2222-2222-2222-222222222222 1.0 MB 2026-12-02 14:30 idle Recent\n"))
	got, err := table.finish()
	if err != nil || len(got) != 1 || got[0].Title != "Recent" || len(table.past) > 1 {
		t.Fatalf("stream: %v %v", got, err)
	}
}

func TestHistoryKeepsUntitledConversation(t *testing.T) {
	const native = "11111111-1111-1111-1111-111111111111"
	table := "ID SIZE MODIFIED STATUS TITLE\n" + native + " 1.0 MB 2026-12-01 14:30 idle\n"
	got, err := parseHistory(table, 1)
	if err != nil || len(got) != 1 || got[0].Native != native || got[0].Title != "" {
		t.Fatalf("untitled: %v %v", got, err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	path := filepath.Join(t.TempDir(), "agy")
	if err := os.WriteFile(path, []byte("#!/bin/sh\ncat <<'TABLE'\n"+table+"TABLE\n"), 0700); err != nil {
		t.Fatal(err)
	}
	found, err := HasConversation(t.Context(), path, "", []string{"PATH=/usr/bin:/bin"}, native)
	if err != nil || !found {
		t.Fatalf("untitled import lookup: %v %v", found, err)
	}
}
