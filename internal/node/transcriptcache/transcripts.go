package transcriptcache

import (
	"database/sql"
	"errors"
	"time"

	"github.com/openvandra/vandra/internal/app"
)

const (
	// maxTranscripts is how many transcripts' indexes are kept.
	maxTranscripts = 4096
	// touchEvery is how stale a transcript's last use may be before
	// taking up its head records it again.
	touchEvery = time.Minute
)

// Head returns how far transcript key is indexed; ok is false if it is
// not, or was under another format, which may count items otherwise.
func (x *Cache) Head(key string) (app.TranscriptHead, bool, error) {
	var h app.TranscriptHead
	var used int64
	var format int
	err := x.r.QueryRow(`SELECT epoch, begun, chained, items, meter, tasks, title, tailed, cut, start, prev, prev_start, used, format FROM transcripts WHERE key = ?`, key).
		Scan(&h.Epoch, &h.Begun, &h.Chained, &h.Items, &h.Meter, &h.Tasks, &h.Title, &h.Tailed, &h.Cut, &h.Start, &h.Prev, &h.PrevStart, &used, &format)
	if errors.Is(err, sql.ErrNoRows) || err == nil && format != x.format {
		return h, false, nil
	}
	if err != nil {
		return h, false, err
	}
	if h.Items == -1 {
		h.Reindex, h.Items = true, 0
	}
	if now := x.stamp(); now-used >= int64(touchEvery) {
		if _, err := x.w.Exec(`UPDATE transcripts SET used = ? WHERE key = ?`, now, key); err != nil {
			return h, false, err
		}
	}
	rows, err := x.r.Query(`SELECT size, full, probe FROM transcript_segments WHERE key = ? ORDER BY seg`, key)
	if err != nil {
		return h, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s app.TranscriptSegment
		if err := rows.Scan(&s.Size, &s.Full, &s.Probe); err != nil {
			return h, false, err
		}
		h.Segments = append(h.Segments, s)
	}
	return h, true, rows.Err()
}

// Mark returns the last mark of transcript key at or before item; ok is
// false if there is none.
func (x *Cache) Mark(key string, item int) (app.TranscriptMark, bool, error) {
	var m app.TranscriptMark
	err := x.r.QueryRow(`SELECT item, seg, line, k FROM transcript_marks WHERE key = ? AND item <= ? ORDER BY item DESC LIMIT 1`, key, item).
		Scan(&m.Item, &m.Seg, &m.Line, &m.K)
	if errors.Is(err, sql.ErrNoRows) {
		return m, false, nil
	}
	return m, err == nil, err
}

// Usage returns what the requests of transcript key's usage items in
// [from, to) used, by item.
func (x *Cache) Usage(key string, from, to int) (map[int]app.Usage, error) {
	rows, err := x.r.Query(`SELECT item, provider, through, model, unpriced, at_ms, input, cache_read, cache_write, cache_write_hour, cache_write_unstated, output, window
		FROM transcript_usage WHERE key = ? AND item >= ? AND item < ?`, key, from, to)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[int]app.Usage{}
	for rows.Next() {
		var item int
		var at int64
		var u app.Usage
		t := &u.Tokens
		if err := rows.Scan(&item, &u.Provider, &u.Through, &u.Model, &u.Unpriced, &at, &t.Input, &t.CacheRead, &t.CacheWrite, &t.CacheWriteHour, &t.CacheWriteUnstated, &t.Output, &u.Window); err != nil {
			return nil, err
		}
		if at != 0 {
			u.At = time.UnixMilli(at)
		}
		out[item] = u
	}
	return out, rows.Err()
}

// Save drops what was kept of transcript key's items from on, then keeps
// marks and usage, and h, all at once. A transcript new to the cache may
// drop those used least recently, to keep maxTranscripts.
func (x *Cache) Save(key string, from int, h app.TranscriptHead, marks []app.TranscriptMark, usage map[int]app.Usage) error {
	tx, err := x.w.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, q := range []string{
		`DELETE FROM transcript_marks WHERE key = ? AND item >= ?`,
		`DELETE FROM transcript_usage WHERE key = ? AND item >= ?`,
	} {
		if _, err := tx.Exec(q, key, from); err != nil {
			return err
		}
	}
	if len(marks) > 0 {
		st, err := tx.Prepare(`INSERT INTO transcript_marks (key, item, seg, line, k) VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		for _, m := range marks {
			if _, err := st.Exec(key, m.Item, m.Seg, m.Line, m.K); err != nil {
				return err
			}
		}
	}
	if len(usage) > 0 {
		st, err := tx.Prepare(`INSERT INTO transcript_usage (key, item, provider, through, model, unpriced, at_ms, input, cache_read, cache_write, cache_write_hour, cache_write_unstated, output, window)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		for item, u := range usage {
			t := u.Tokens
			var at int64
			if !u.At.IsZero() {
				at = u.At.UnixMilli()
			}
			if _, err := st.Exec(key, item, u.Provider, u.Through, u.Model, u.Unpriced, at, t.Input, t.CacheRead, t.CacheWrite, t.CacheWriteHour, t.CacheWriteUnstated, t.Output, u.Window); err != nil {
				return err
			}
		}
	}
	if _, err := tx.Exec(`DELETE FROM transcript_segments WHERE key = ?`, key); err != nil {
		return err
	}
	for i, s := range h.Segments {
		if _, err := tx.Exec(`INSERT INTO transcript_segments (key, seg, size, full, probe) VALUES (?, ?, ?, ?, ?)`, key, i, s.Size, s.Full, s.Probe); err != nil {
			return err
		}
	}
	if h.Reindex {
		h.Items = -1
	}
	res, err := tx.Exec(`UPDATE transcripts SET epoch = ?, begun = ?, chained = ?, items = ?, meter = ?, tasks = ?, title = ?, tailed = ?, cut = ?, start = ?, prev = ?, prev_start = ?, used = ?, format = ? WHERE key = ?`,
		h.Epoch, h.Begun, h.Chained, h.Items, h.Meter, h.Tasks, h.Title, h.Tailed, h.Cut, int64(h.Start), h.Prev, int64(h.PrevStart), x.stamp(), x.format, key)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if _, err := tx.Exec(`INSERT INTO transcripts (key, epoch, begun, chained, items, meter, tasks, title, tailed, cut, start, prev, prev_start, used, format) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			key, h.Epoch, h.Begun, h.Chained, h.Items, h.Meter, h.Tasks, h.Title, h.Tailed, h.Cut, int64(h.Start), h.Prev, int64(h.PrevStart), x.stamp(), x.format); err != nil {
			return err
		}
		if err := x.prune(tx); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// prune drops the transcripts used least recently beyond maxTranscripts.
func (x *Cache) prune(tx *sql.Tx) error {
	var n int
	if err := tx.QueryRow(`SELECT count(*) FROM transcripts`).Scan(&n); err != nil || n <= x.maxTranscripts {
		return err
	}
	for _, q := range []string{
		`CREATE TEMP TABLE IF NOT EXISTS pruned (key TEXT PRIMARY KEY)`,
		`DELETE FROM pruned`,
	} {
		if _, err := tx.Exec(q); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT INTO pruned SELECT key FROM transcripts ORDER BY used LIMIT ?`, n-x.maxTranscripts); err != nil {
		return err
	}
	for _, table := range []string{"transcripts", "transcript_segments", "transcript_marks", "transcript_usage"} {
		if _, err := tx.Exec(`DELETE FROM ` + table + ` WHERE key IN (SELECT key FROM pruned)`); err != nil {
			return err
		}
	}
	return nil
}
