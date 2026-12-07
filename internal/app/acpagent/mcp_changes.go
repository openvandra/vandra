package acpagent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"sync"
	"time"
)

func (m *mcpServer) notifyLocked() {
	m.revision++
	close(m.changed)
	m.changed = make(chan struct{})
}

func (m *mcpServer) changes(w http.ResponseWriter, r *http.Request) {
	since := r.URL.Query().Get("since")
	m.mu.Lock()
	revision, changed := m.revision, m.changed
	m.mu.Unlock()
	if since == strconv.FormatUint(revision, 10) {
		timer := time.NewTimer(20 * time.Second)
		defer timer.Stop()
		select {
		case <-r.Context().Done():
			return
		case <-timer.C:
		case <-changed:
		}
	}
	m.mu.Lock()
	revision = m.revision
	m.mu.Unlock()
	_, _ = io.WriteString(w, strconv.FormatUint(revision, 10))
}

func mcpChanges(ctx context.Context, client *http.Client, address, token string, out io.Writer, writes *sync.Mutex) error {
	since := ""
	for {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, address+"/changes?since="+since, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 32))
		_ = resp.Body.Close()
		if err != nil {
			return err
		}
		if resp.StatusCode != http.StatusOK {
			return io.ErrUnexpectedEOF
		}
		next := string(b)
		if _, err := strconv.ParseUint(next, 10, 64); err != nil {
			return err
		}
		if since != "" && next != since {
			writes.Lock()
			err = json.NewEncoder(out).Encode(map[string]string{"jsonrpc": "2.0", "method": "notifications/tools/list_changed"})
			writes.Unlock()
			if err != nil {
				return err
			}
		}
		since = next
	}
}
