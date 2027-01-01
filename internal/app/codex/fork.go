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

	"github.com/openvandra/vandra/internal/app"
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

type rolloutMeta struct {
	HasCards      bool
	ID            string
	Provider      string
	ForkedFrom    string
	ForkedOrdinal *int64
}

// readRolloutMeta parses path's leading session_meta record and verifies that
// payload.id equals expectedID.
func readRolloutMeta(path, expectedID string) (rolloutMeta, bool) {
	if path == "" || expectedID == "" {
		return rolloutMeta{}, false
	}
	f, err := os.Open(path)
	if err != nil {
		return rolloutMeta{}, false
	}
	defer func() { _ = f.Close() }()
	var meta struct {
		Type    string `json:"type"`
		Payload struct {
			ID           string          `json:"id"`
			Provider     string          `json:"model_provider"`
			From         string          `json:"forked_from_id"`
			Ordinal      *int64          `json:"forked_from_ordinal_exclusive"`
			DynamicTools json.RawMessage `json:"dynamic_tools"`
		} `json:"payload"`
	}
	if json.NewDecoder(io.LimitReader(f, maxMeta)).Decode(&meta) != nil ||
		meta.Type != "session_meta" || meta.Payload.ID != expectedID {
		return rolloutMeta{}, false
	}
	return rolloutMeta{
		HasCards:      hasCardTool(meta.Payload.DynamicTools),
		ID:            meta.Payload.ID,
		Provider:      meta.Payload.Provider,
		ForkedFrom:    meta.Payload.From,
		ForkedOrdinal: meta.Payload.Ordinal,
	}, true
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

var _ app.ForkChecker = (*Agent)(nil)

// CheckFork refuses a copy or rewind of s.ForkFrom cut through item s.ForkAt
// unless s.ForkAt can be verified in s.ForkFrom's unique, identity-verified
// rollout segment or its native fork parents. Missing rollouts, mismatched
// session_meta, stat errors, or non-unique paths fail closed before
// session.rewind unbinds s.Native.
func (a *Agent) CheckFork(s app.SessionRef) error {
	if s.ForkFrom == "" || s.ForkAt == "" {
		return nil
	}
	if _, err := a.turnOf(s.ForkFrom, s.ForkAt); err != nil {
		return fmt.Errorf("%w: this message is not in the current thread segment; choose a later message or rewind to the start", app.ErrForkPoint)
	}
	return nil
}

// verifiedRolloutParts resolves thread's rollout and any copied fork
// ancestors, always re-checking glob uniqueness and verifying each segment's
// session_meta.payload.id.
func (a *Agent) verifiedRolloutParts(thread string) ([]app.Part, error) {
	path, meta, ok := a.resolveUniqueRollout(thread)
	if !ok {
		return nil, fmt.Errorf("codex: rollout for %s is missing, ambiguous, or mismatched", thread)
	}
	var parts []app.Part
	limit := int64(math.MaxInt64)
	curMeta := meta
	for range maxForks {
		if curMeta.ForkedFrom == "" || curMeta.ForkedOrdinal == nil || !validThread(curMeta.ForkedFrom) {
			break
		}
		limit = min(limit, *curMeta.ForkedOrdinal)
		parentPath, parentMeta, ok := a.resolveUniqueRollout(curMeta.ForkedFrom)
		if !ok {
			break
		}
		size, err := before(parentPath, limit)
		if err != nil {
			break
		}
		parts = append(parts, app.Part{Path: parentPath, Size: size})
		curMeta = parentMeta
	}
	slices.Reverse(parts)
	return append(parts, app.Part{Path: path, Size: math.MaxInt64}), nil
}

// turnOf finds the turn of thread's that completed item, in its verified
// rollout or the verified parts of others it copied.
func (a *Agent) turnOf(thread, item string) (string, error) {
	parts, err := a.verifiedRolloutParts(thread)
	if err != nil {
		return "", err
	}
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
