package agy

import (
	"bufio"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/agentplugin"
)

func TestDiscoveryAndManagedTurnsNeverStartAgy(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("native terminal requires Unix")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "agy")
	mark := filepath.Join(dir, "started")
	t.Setenv("VANDRA_TEST_MARKER", mark)
	if err := os.WriteFile(path, []byte("#!/bin/sh\ntouch \"$VANDRA_TEST_MARKER\"\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	a, err := Open(t.Context(), agentplugin.Init{Program: path})
	if err != nil {
		t.Fatal(err)
	}
	if a.(app.TerminalAgent).TerminalProgram() != path {
		t.Fatal("wrong terminal executable")
	}
	if err := a.Turn(t.Context(), app.SessionRef{}, app.Prompt{}, nil); err == nil {
		t.Fatal("accepted managed turn")
	}
	if _, err := os.Stat(mark); !os.IsNotExist(err) {
		t.Fatal("discovery or managed turn ran the executable")
	}
}

func TestSavedManagedTranscriptIsReadable(t *testing.T) {
	dir := t.TempDir()
	recordings := filepath.Join(dir, "transcripts")
	if err := os.Mkdir(recordings, 0o700); err != nil {
		t.Fatal(err)
	}
	data := `{"kind":"user","id":"first","text":"Order the seedlings"}
{"kind":"agent","id":"second","text":"The seedlings are ordered."}
`
	if err := os.WriteFile(filepath.Join(recordings, "saved.jsonl"), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	a := agent{dir: dir}
	saved, err := os.Open(a.Transcript(app.SessionRef{ID: "new-view", Native: "saved"}).Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = saved.Close() }()
	lines := bufio.NewScanner(saved)
	for i, want := range []string{"Order the seedlings", "The seedlings are ordered."} {
		if !lines.Scan() {
			t.Fatalf("missing transcript item %d: %v", i, lines.Err())
		}
		items, err := a.Project(lines.Bytes())
		if err != nil || len(items) != 1 {
			t.Fatalf("projected items: %v, %v", items, err)
		}
		item := items[0]
		if got := item.GetUser().GetText() + item.GetAgent().GetText(); got != want {
			t.Fatalf("message %d = %q, want %q", i, got, want)
		}
	}
}
