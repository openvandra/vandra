// Package transcriptcache keeps what the Node read of the agents'
// transcripts, so as not to read it again: the text of what was said, to
// find the sessions that mention some text, and where the items of each
// transcript are. It is a cache: all it holds can be read again from the
// agents' own files.
package transcriptcache

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app"
	"github.com/openvandra/vandra/internal/node/sqlitedb"
)

// version covers both the schema and how text is indexed.
const version = 18

// Formats 5 to 7 share their offset origin. The usage of format 5 lacks the
// route and context window, and the tasks of format 6 those Claude Code's
// Monitor and commands moved to the background left running. Replay even
// indexes without either: their turns may already depend on the origin. The
// app verifies file probes before reuse.
const (
	upgrade16 = `
UPDATE transcripts SET format = 7, items = -1 WHERE format IN (5, 6);
DROP TABLE transcript_usage;
` + usageSchema
	upgrade17 = `
UPDATE transcripts SET format = 7, items = -1 WHERE format = 6;
DELETE FROM transcript_usage;
DELETE FROM transcript_marks;
`
)

const schema = `
CREATE TABLE files (
	path TEXT PRIMARY KEY,
	agent TEXT NOT NULL,
	native TEXT NOT NULL,
	project TEXT NOT NULL,
	pos INTEGER NOT NULL,
	size INTEGER NOT NULL,
	mod INTEGER NOT NULL
);
CREATE INDEX files_project ON files (project);
CREATE TABLE entries (
	id INTEGER PRIMARY KEY,
	agent TEXT NOT NULL,
	native TEXT NOT NULL,
	item TEXT NOT NULL,
	path TEXT NOT NULL,
	at INTEGER NOT NULL,
	text TEXT NOT NULL,
	UNIQUE (agent, native, item)
);
CREATE INDEX entries_path ON entries (path);
-- Kept in step with entries by hand: triggers would have every row
-- written flush the full text index.
CREATE VIRTUAL TABLE texts USING fts5 (text, content = 'entries', content_rowid = 'id', tokenize = 'trigram');

CREATE TABLE transcripts (
	key TEXT PRIMARY KEY,
	epoch BLOB,
	begun INTEGER NOT NULL,
	chained INTEGER NOT NULL,
	items INTEGER NOT NULL,
	meter BLOB,
	tasks BLOB,
	title TEXT NOT NULL,
	tailed INTEGER NOT NULL,
	cut INTEGER NOT NULL,
	start INTEGER NOT NULL,
	prev BLOB,
	prev_start INTEGER NOT NULL,
	used INTEGER NOT NULL,
	format INTEGER NOT NULL
);
CREATE INDEX transcripts_used ON transcripts (used);
CREATE TABLE transcript_segments (
	key TEXT NOT NULL,
	seg INTEGER NOT NULL,
	size INTEGER NOT NULL,
	full INTEGER NOT NULL,
	probe BLOB,
	PRIMARY KEY (key, seg)
) WITHOUT ROWID;
CREATE TABLE transcript_marks (
	key TEXT NOT NULL,
	item INTEGER NOT NULL,
	seg INTEGER NOT NULL,
	line INTEGER NOT NULL,
	k INTEGER NOT NULL,
	PRIMARY KEY (key, item)
) WITHOUT ROWID;
` + usageSchema

const usageSchema = `
CREATE TABLE transcript_usage (
	key TEXT NOT NULL,
	item INTEGER NOT NULL,
	provider TEXT NOT NULL,
	through TEXT NOT NULL,
	model TEXT NOT NULL,
	unpriced INTEGER NOT NULL,
	at_ms INTEGER NOT NULL,
	input INTEGER NOT NULL,
	cache_read INTEGER NOT NULL,
	cache_write INTEGER NOT NULL,
	cache_write_hour INTEGER NOT NULL,
	cache_write_unstated INTEGER NOT NULL,
	output INTEGER NOT NULL,
	window INTEGER NOT NULL,
	PRIMARY KEY (key, item)
) WITHOUT ROWID;
`

// Cache is the cache in one SQLite file.
type Cache struct {
	db   *sqlitedb.DB
	w, r *sql.DB
	// maxTranscripts bounds the transcripts indexed; beyond it, those
	// used least recently are dropped.
	maxTranscripts int
	// format is app.TranscriptFormat, which the transcripts' indexes are
	// kept under: one kept under another is not taken up.
	format int
	// stamped is the last time a use was stamped with, in unix nanoseconds.
	stamped atomic.Int64
}

// stamp is now, as a transcript's use is stamped with: later than any
// stamp before, as a clock may say the same time twice (Windows's steps
// are coarse), and uses must be told apart in order.
func (x *Cache) stamp() int64 {
	for {
		last := x.stamped.Load()
		now := max(time.Now().UnixNano(), last+1)
		if x.stamped.CompareAndSwap(last, now) {
			return now
		}
	}
}

var (
	_ app.SearchIndex     = (*Cache)(nil)
	_ app.TranscriptIndex = (*Cache)(nil)
)

// Open preserves transcript offsets from v16 on and replaces older caches.
func Open(path string) (*Cache, error) {
	db, err := sqlitedb.OpenCacheWithUpgrade(path, schema, version, map[int]string{16: upgrade16, 17: upgrade17})
	if err != nil {
		return nil, err
	}
	return &Cache{db: db, w: db.W, r: db.R, maxTranscripts: maxTranscripts, format: app.TranscriptFormat}, nil
}

func (x *Cache) Close() error { return x.db.Close() }

// Files lists the files indexed, by path.
func (x *Cache) Files() (map[string]app.IndexedFile, error) {
	rows, err := x.r.Query(`SELECT path, agent, native, project, pos, size, mod FROM files`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]app.IndexedFile{}
	for rows.Next() {
		var f app.IndexedFile
		if err := rows.Scan(&f.Path, &f.Agent, &f.Native, &f.Project, &f.Pos, &f.Size, &f.Mod); err != nil {
			return nil, err
		}
		out[f.Path] = f
	}
	return out, rows.Err()
}

// Add keeps entries, read from f up to f.Pos, and how far f is read. An
// entry for an item kept before replaces it.
func (x *Cache) Add(f app.IndexedFile, entries []app.Said) error {
	tx, err := x.w.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	stmts := map[string]*sql.Stmt{}
	for name, q := range map[string]string{
		"old":    `SELECT id, text FROM entries WHERE agent = ? AND native = ? AND item = ?`,
		"insert": `INSERT INTO entries (agent, native, item, path, at, text) VALUES (?, ?, ?, ?, ?, ?)`,
		"update": `UPDATE entries SET path = ?, at = ?, text = ? WHERE id = ?`,
		"unfind": `INSERT INTO texts (texts, rowid, text) VALUES ('delete', ?, ?)`,
		"find":   `INSERT INTO texts (rowid, text) VALUES (?, ?)`,
	} {
		st, err := tx.Prepare(q)
		if err != nil {
			return err
		}
		defer func() { _ = st.Close() }()
		stmts[name] = st
	}
	for _, e := range entries {
		var id int64
		var old string
		err := stmts["old"].QueryRow(f.Agent, f.Native, e.Item).Scan(&id, &old)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			res, err := stmts["insert"].Exec(f.Agent, f.Native, e.Item, f.Path, e.At, e.Text)
			if err != nil {
				return err
			}
			if id, err = res.LastInsertId(); err != nil {
				return err
			}
		case err != nil:
			return err
		default:
			if _, err := stmts["unfind"].Exec(id, old); err != nil {
				return err
			}
			if _, err := stmts["update"].Exec(f.Path, e.At, e.Text, id); err != nil {
				return err
			}
		}
		if _, err := stmts["find"].Exec(id, e.Text); err != nil {
			return err
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO files (path, agent, native, project, pos, size, mod) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		f.Path, f.Agent, f.Native, f.Project, f.Pos, f.Size, f.Mod); err != nil {
		return err
	}
	return tx.Commit()
}

// Forget drops what was read from the file at path, as when it was
// rewritten or removed.
func (x *Cache) Forget(path string) error {
	tx, err := x.w.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`INSERT INTO texts (texts, rowid, text) SELECT 'delete', id, text FROM entries WHERE path = ?`, path); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM entries WHERE path = ?`, path); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM files WHERE path = ?`, path); err != nil {
		return err
	}
	return tx.Commit()
}

// minTrigram is the shortest text the index itself finds; shorter text is
// looked for in every entry.
const minTrigram = 3

// Search finds up to limit sessions that mention text, whatever its case,
// the latest first: only those read from files of project, by its
// directory, unless project is "".
func (x *Cache) Search(ctx context.Context, text string, limit int, project string) ([]app.Mention, error) {
	from, where, args := `texts JOIN entries e ON e.id = texts.rowid`, `texts MATCH ?`, []any{phrase(text)}
	if utf8.RuneCountInString(text) < minTrigram {
		from, where, args = `entries e`, `e.text LIKE ? ESCAPE '\'`, []any{"%" + likeEscaper.Replace(text) + "%"}
	}
	if project != "" {
		where += ` AND e.path IN (SELECT path FROM files WHERE project = ?)`
		args = append(args, project)
	}
	rows, err := x.r.QueryContext(ctx, `SELECT e.agent, e.native, e.item, max(e.at), e.text, count(*)
		FROM `+from+` WHERE `+where+`
		GROUP BY e.agent, e.native ORDER BY 4 DESC LIMIT ?`, append(args, limit)...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []app.Mention
	for rows.Next() {
		var h app.Mention
		var body string
		if err := rows.Scan(&h.Agent, &h.Native, &h.Item, &h.At, &body, &h.Matches); err != nil {
			return nil, err
		}
		h.Before, h.Match, h.After = snippet(body, text)
		out = append(out, h)
	}
	return out, rows.Err()
}

// phrase quotes text as one FTS5 string, matched as it is written.
func phrase(text string) string { return `"` + strings.ReplaceAll(text, `"`, `""`) + `"` }

var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
