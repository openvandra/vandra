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
	if m.detached {
		m.mu.Unlock()
		http.Error(w, "restarting", http.StatusServiceUnavailable)
		return
	}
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
	if m.detached {
		m.mu.Unlock()
		http.Error(w, "restarting", http.StatusServiceUnavailable)
		return
	}
	revision = m.revision
	m.mu.Unlock()
	_, _ = io.WriteString(w, strconv.FormatUint(revision, 10))
}

func mcpChanges(ctx context.Context, client *http.Client, address, token string, retryable bool, out io.Writer, writes *sync.Mutex) error {
	since := ""
	var deadline time.Time
	backoff := 50 * time.Millisecond
	retry := func(err error) bool {
		if ctx.Err() != nil {
			return false
		}
		since = ""
		return sleepRetry(ctx, &deadline, &backoff)
	}
	for {
		pollCtx, pollCancel := context.WithTimeout(ctx, 60*time.Second)
		req, err := http.NewRequestWithContext(pollCtx, http.MethodGet, address+"/changes?since="+since, nil)
		if err != nil {
			pollCancel()
			return err
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			pollCancel()
			if retryable && retry(err) {
				continue
			}
			return err
		}
		b, err := io.ReadAll(io.LimitReader(resp.Body, 32))
		_ = resp.Body.Close()
		pollCancel()
		if err != nil {
			if retryable && retry(err) {
				continue
			}
			return err
		}
		if resp.StatusCode == http.StatusServiceUnavailable {
			if retry(errMCPDetached) {
				continue
			}
			return errMCPDetached
		}
		if resp.StatusCode != http.StatusOK {
			return io.ErrUnexpectedEOF
		}
		deadline = time.Time{}
		backoff = 50 * time.Millisecond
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
