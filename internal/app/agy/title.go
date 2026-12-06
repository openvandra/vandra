package agy

import (
	"bufio"
	"context"
	"database/sql"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	_ "modernc.org/sqlite"
)

var conversationID = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)

func (agent) TerminalTitle(ctx context.Context, pid int, conversation string) (string, string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", ""
	}
	root := filepath.Join(home, ".gemini", "antigravity-cli")
	if pid > 0 {
		if presence, err := filepath.EvalSymlinks(filepath.Join(root, "presence")); err == nil {
			if live := heldConversation(ctx, pid, presence); live != "" {
				conversation = live
			}
		}
	}
	if !conversationID.MatchString(conversation) {
		return "", ""
	}
	u := url.URL{Scheme: "file", Path: filepath.Join(root, "conversation_summaries.db"), RawQuery: "mode=ro"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return conversation, ""
	}
	defer func() { _ = db.Close() }()
	var title string
	if err := db.QueryRowContext(ctx, "SELECT substr(title,1,200) FROM conversation_summaries WHERE conversation_id=?", conversation).Scan(&title); err != nil || strings.TrimSpace(title) == "" {
		// The search index contains submitted input, including the first turn
		// before the CLI has generated a summary.
		_ = db.QueryRowContext(ctx, "SELECT substr(user_body,1,200) FROM conversations_fts WHERE conversation_id=? AND user_body != '' ORDER BY chunk_index LIMIT 1", conversation).Scan(&title)
	}
	return conversation, title
}

// Agy holds presence/<conversation>.lock in the CLI process. Directory or
// timestamp matching would mix two terminals working in the same checkout.
func heldConversation(ctx context.Context, pid int, presence string) string {
	fromPath := func(path string) string {
		if filepath.Dir(path) == presence {
			if id, ok := strings.CutSuffix(filepath.Base(path), ".lock"); ok && conversationID.MatchString(id) {
				return id
			}
		}
		return ""
	}
	if runtime.GOOS == "linux" {
		dir := filepath.Join("/proc", strconv.Itoa(pid), "fd")
		f, err := os.Open(dir)
		if err != nil {
			return ""
		}
		defer func() { _ = f.Close() }()
		for ctx.Err() == nil {
			names, err := f.Readdirnames(64)
			for _, name := range names {
				path, _ := os.Readlink(filepath.Join(dir, name))
				if id := fromPath(path); id != "" {
					return id
				}
			}
			if err != nil {
				break
			}
		}
		return ""
	}
	if runtime.GOOS != "darwin" {
		return ""
	}
	cmd := exec.CommandContext(ctx, "/usr/sbin/lsof", "-nP", "-a", "-p", strconv.Itoa(pid), "-Fn")
	out, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return ""
	}
	scan := bufio.NewScanner(io.LimitReader(out, 1<<20))
	var id string
	for scan.Scan() {
		if path, ok := strings.CutPrefix(scan.Text(), "n"); ok {
			if id = fromPath(path); id != "" {
				break
			}
		}
	}
	_ = out.Close()
	_ = cmd.Wait()
	return id
}
