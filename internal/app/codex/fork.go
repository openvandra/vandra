package codex

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"

	"github.com/Bowl42/vandra/internal/app"
)

const (
	// maxForks bounds how many originals a fork's history is followed
	// through.
	maxForks = 16
	// maxMeta bounds a rollout's first record, which names its original.
	maxMeta = 1 << 20
	// maxLine bounds a rollout record read for the turn of an item, as the
	// Node bounds those it reads for transcripts.
	maxLine = 64 << 20
)

// Transcript is s's rollout. Codex keeps what a fork copied in the
// original's rollout, so a fork's transcript starts there.
func (a *Agent) Transcript(s app.SessionRef) app.Transcript {
	path := a.TranscriptPath(s)
	return app.Transcript{Copied: a.copied(path), Path: path}
}

// copied returns the parts of other rollouts that the rollout at path
// continues: the records of its original before the fork, and so on back.
// Ordinals run on from original to fork, so one limit cuts every part.
func (a *Agent) copied(path string) []app.Part {
	var parts []app.Part
	limit := int64(math.MaxInt64)
	for range maxForks {
		from, ordinal, ok := forkedFrom(path)
		if !ok || !validThread(from) {
			break
		}
		limit = min(limit, ordinal)
		path = a.TranscriptPath(app.SessionRef{Native: from})
		size, err := before(path, limit)
		if err != nil {
			break
		}
		parts = append(parts, app.Part{Path: path, Size: size})
	}
	slices.Reverse(parts)
	return parts
}

// forkedFrom reads which thread, up to which ordinal, the rollout at path
// was forked from.
func forkedFrom(path string) (string, int64, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, false
	}
	defer func() { _ = f.Close() }()
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			From    string `json:"forked_from_id"`
			Ordinal *int64 `json:"forked_from_ordinal_exclusive"`
		} `json:"payload"`
	}
	if json.NewDecoder(io.LimitReader(f, maxMeta)).Decode(&meta) != nil || meta.Type != "session_meta" ||
		meta.Payload.From == "" || meta.Payload.Ordinal == nil {
		return "", 0, false
	}
	return meta.Payload.From, *meta.Payload.Ordinal, true
}

// before returns the bytes of the rollout at path holding its records with
// ordinals below limit, ending after a newline.
func before(path string, limit int64) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer func() { _ = f.Close() }()
	r := bufio.NewReader(f)
	var size int64
	for {
		n, ord, err := record(r)
		if err != nil {
			if errors.Is(err, io.EOF) {
				return size, nil
			}
			return 0, err
		}
		if ord >= limit {
			return size, nil
		}
		size += n
	}
}

var ordinalKey = []byte(`"ordinal":`)

// record skips one whole line and returns its length and the ordinal near
// its start, where Codex writes it; a line without one counts as -1.
func record(r *bufio.Reader) (int64, int64, error) {
	var n int64
	ord := int64(-1)
	for first := true; ; first = false {
		chunk, err := r.ReadSlice('\n')
		n += int64(len(chunk))
		if first {
			if i := bytes.Index(chunk, ordinalKey); i >= 0 {
				digits := chunk[i+len(ordinalKey):]
				end := 0
				for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
					end++
				}
				if v, perr := strconv.ParseInt(string(digits[:end]), 10, 64); perr == nil {
					ord = v
				}
			}
		}
		switch {
		case err == nil:
			return n, ord, nil
		case !errors.Is(err, bufio.ErrBufferFull):
			// An unfinished last line is not a record yet.
			return 0, 0, err
		}
	}
}

// turnOf finds the turn of thread's that completed item, in its rollout
// or the parts of others it copied.
func (a *Agent) turnOf(thread, item string) (string, error) {
	t := a.Transcript(app.SessionRef{Native: thread})
	parts := append(t.Copied, app.Part{Path: t.Path, Size: math.MaxInt64})
	for _, p := range parts {
		if turn, ok := completedIn(p, item); ok {
			return turn, nil
		}
	}
	return "", fmt.Errorf("codex: no turn of %s completed item %s", thread, item)
}

// completedIn reads part p of a rollout for the turn an item completed in.
func completedIn(p app.Part, item string) (string, bool) {
	f, err := os.Open(p.Path)
	if err != nil {
		return "", false
	}
	defer func() { _ = f.Close() }()
	sc := bufio.NewScanner(io.LimitReader(f, p.Size))
	sc.Buffer(nil, maxLine)
	needle := []byte(strconv.Quote(item))
	for sc.Scan() {
		if !bytes.Contains(sc.Bytes(), needle) {
			continue
		}
		var l rolloutLine
		var it rolloutItem
		if json.Unmarshal(sc.Bytes(), &l) != nil || l.Type != "event_msg" || l.Payload.Type != "item_completed" ||
			json.Unmarshal(l.Payload.Item, &it) != nil || it.ID != item || l.Payload.TurnID == "" {
			continue
		}
		return l.Payload.TurnID, true
	}
	return "", false
}
