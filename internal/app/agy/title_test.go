package agy

import (
	"bufio"
	"database/sql"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func TestHeldConversationTitle(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("Unix terminal")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	presence := filepath.Join(root, "presence")
	if err := os.MkdirAll(presence, 0700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.Join(root, "conversation_summaries.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.Exec("CREATE TABLE conversation_summaries(conversation_id TEXT PRIMARY KEY,title TEXT); CREATE TABLE conversations_fts(conversation_id TEXT,chunk_index INTEGER,user_body TEXT)"); err != nil {
		t.Fatal(err)
	}
	var cmd *exec.Cmd
	var input io.WriteCloser
	var output *bufio.Scanner
	var previous string
	ids := []string{"11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"}
	for i, id := range ids {
		path := filepath.Join(presence, id+".lock")
		if err := os.WriteFile(path, nil, 0600); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			cmd = exec.CommandContext(t.Context(), "/bin/sh", "-c", `
exec 3<"$1"
echo ready
read -r next
exec 3<&-
exec 3<"$next"
echo ready
read -r end
`, "sh", path)
			input, err = cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			out, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			output = bufio.NewScanner(out)
			if err := cmd.Start(); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		} else if _, err := io.WriteString(input, path+"\n"); err != nil {
			t.Fatal(err)
		}
		if !output.Scan() {
			t.Fatal("lock was not opened")
		}
		first := []string{"Fix irrigation", "Plan harvest"}[i]
		if _, err := db.Exec("INSERT INTO conversations_fts VALUES (?,0,?)", id, first); err != nil {
			t.Fatal(err)
		}
		a := agent{}
		native, title := a.TerminalTitle(t.Context(), cmd.Process.Pid, previous)
		if native != id || title != first {
			t.Fatalf("first prompt: %q %q", native, title)
		}
		if _, err := db.Exec("INSERT INTO conversation_summaries VALUES (?,?)", id, first+" summary"); err != nil {
			t.Fatal(err)
		}
		if native, title = a.TerminalTitle(t.Context(), 0, native); native != id || title != first+" summary" {
			t.Fatalf("saved title: %q %q", native, title)
		}
		previous = native
	}
}
