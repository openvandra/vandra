package agyplan

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/app/internal/agentprocess"
)

var conversationRow = regexp.MustCompile(`^([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12})\s+\S+\s+\S+\s+(\d{4}-\d{2}-\d{2} \d{2}:\d{2})\s+(?:idle|active)(?:\s+(.*))?$`)

// History reads the documented, read-only CLI table, retaining only recent
// entries. The CLI offers size/oldest ordering, but no recent-first pagination.
func History(ctx context.Context, path, dir string, env []string, limit int) ([]app.Past, error) {
	if limit <= 0 {
		return nil, nil
	}
	return readHistory(ctx, path, dir, env, min(limit, 200), "")
}

// HasConversation checks a native ID through the same public interface without
// restricting membership to the most recent page.
func HasConversation(ctx context.Context, path, dir string, env []string, native string) (bool, error) {
	if native == "" {
		return false, nil
	}
	past, err := readHistory(ctx, path, dir, env, 1, native)
	return len(past) > 0, err
}

func readHistory(ctx context.Context, path, dir string, env []string, limit int, native string) ([]app.Past, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, err := agentprocess.Command(path, "conversations", "list", "--limit", "0")
	if err != nil {
		return nil, errMissing
	}
	out := historyTable{limit: limit, native: native, stop: cancel}
	cmd.Dir, cmd.Env, cmd.Stdout = dir, env, &out
	cmd.WaitDelay = time.Second
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	tree, err := agentprocess.StartTied(cmd)
	if err != nil {
		return nil, errMissing
	}
	defer tree.Kill()
	stop := context.AfterFunc(ctx, tree.Kill)
	err = cmd.Wait()
	if !stop() || ctx.Err() != nil {
		return nil, errTimeout
	}
	if err != nil {
		return nil, errExit
	}
	return out.finish()
}

type historyTable struct {
	limit      int
	native     string
	pending    []byte
	past       []app.Past
	recognized bool
	stop       context.CancelFunc
}

func (t *historyTable) Write(b []byte) (int, error) {
	size := len(b)
	for len(b) > 0 {
		n := bytes.IndexByte(b, '\n')
		if n < 0 {
			n = len(b)
		}
		if len(t.pending)+n > maxOutput {
			if t.stop != nil {
				t.stop()
			}
			return 0, errTooLarge
		}
		t.pending = append(t.pending, b[:n]...)
		b = b[n:]
		if len(b) == 0 {
			break
		}
		if err := t.line(string(t.pending)); err != nil {
			if t.stop != nil {
				t.stop()
			}
			return 0, err
		}
		t.pending = t.pending[:0]
		b = b[1:]
	}
	return size, nil
}

func (t *historyTable) line(line string) error {
	line = strings.TrimSpace(line)
	if line == "No saved conversations found." || strings.Contains(line, "ID") && strings.Contains(line, "MODIFIED") {
		t.recognized = true
	}
	m := conversationRow.FindStringSubmatch(line)
	if m == nil || t.native != "" && m[1] != t.native {
		return nil
	}
	updated, err := time.ParseInLocation("2006-01-02 15:04", m[2], time.Local)
	if err != nil {
		return errors.New("agy: invalid conversation date")
	}
	t.past = append(t.past, app.Past{Native: m[1], Title: m[3], Updated: updated})
	slices.SortFunc(t.past, func(a, b app.Past) int {
		if n := b.Updated.Compare(a.Updated); n != 0 {
			return n
		}
		return strings.Compare(a.Native, b.Native)
	})
	t.past = t.past[:min(len(t.past), t.limit)]
	return nil
}

func (t *historyTable) finish() ([]app.Past, error) {
	if err := t.line(string(t.pending)); err != nil {
		return nil, err
	}
	if !t.recognized {
		return nil, errors.New("agy: unrecognized conversation list")
	}
	return t.past, nil
}

func parseHistory(text string, limit int) ([]app.Past, error) {
	t := historyTable{limit: limit}
	if _, err := t.Write([]byte(text)); err != nil {
		return nil, err
	}
	return t.finish()
}
