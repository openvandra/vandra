package claude

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/openvandra/vandra/internal/app"
)

// maxForkLine bounds one transcript line CheckFork reads, as the Node
// bounds one it shows. A transcript with a longer one, whose entry it
// cannot place, is left to Claude Code.
const maxForkLine = 64 << 20

var errLongLine = errors.New("claude: a transcript line is too long to read")

// CheckFork refuses a copy of s.ForkFrom cut through entry s.ForkAt that
// "--resume <id> --resume-session-at <entry>" would fail to make: Claude
// Code resumes a session as the chain of entries its latest message
// hangs from, back to the session's start or its last compaction, so an
// entry before that compaction, or on a branch the conversation has since
// left, is not there to resume at. It reads what Claude Code wrote and
// changes nothing; a transcript it cannot read is left to Claude Code.
func (a *Agent) CheckFork(s app.SessionRef) error {
	entry, ok := forkEntry(s.ForkAt)
	if !ok {
		return fmt.Errorf("%w: %q names no message Claude Code wrote", app.ErrForkPoint, s.ForkAt)
	}
	f, err := os.Open(a.TranscriptPath(app.SessionRef{Native: s.ForkFrom, Cwd: s.Cwd}))
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }()
	t, err := readChain(f)
	if err != nil {
		return nil
	}
	return t.reaches(entry)
}

// chain is what a transcript says of how its entries hang together.
type chain struct {
	// parent is each entry's parent; at is its line, from 1.
	parent map[string]string
	at     map[string]int
	// tip is the latest message of the main conversation, compacted the
	// line of the last compaction, 0 for none.
	tip       string
	compacted int
}

// reaches says why the conversation resumed from the chain's tip does not
// hold entry, if it does not.
func (c chain) reaches(entry string) error {
	line, ok := c.at[entry]
	if !ok {
		return fmt.Errorf("%w: the message is not in the conversation's transcript", app.ErrForkPoint)
	}
	// Bounded by the entries read, should a parent ever lead back round.
	for id, n := c.tip, 0; id != "" && n <= len(c.parent); id, n = c.parent[id], n+1 {
		if id == entry {
			return nil
		}
	}
	if line < c.compacted {
		return fmt.Errorf("%w: the conversation was compacted after this message, and Claude Code goes on only from after its compaction; choose a later message", app.ErrForkPoint)
	}
	return fmt.Errorf("%w: this message is on a branch the conversation has since left, which Claude Code does not go on from; choose a message on its latest branch", app.ErrForkPoint)
}

// readChain reads the main conversation's entries of a transcript, its
// subagents' and lines it cannot read passed over.
func readChain(r io.Reader) (chain, error) {
	c := chain{parent: map[string]string{}, at: map[string]int{}}
	br := bufio.NewReaderSize(r, 64<<10)
	for n := 1; ; n++ {
		line, err := boundedLine(br, maxForkLine)
		var e struct {
			Type      string `json:"type"`
			Subtype   string `json:"subtype"`
			UUID      string `json:"uuid"`
			Parent    string `json:"parentUuid"`
			Sidechain bool   `json:"isSidechain"`
		}
		if len(line) > 0 && json.Unmarshal(line, &e) == nil && e.UUID != "" && !e.Sidechain {
			c.parent[e.UUID], c.at[e.UUID] = e.Parent, n
			switch {
			case e.Type == "system" && e.Subtype == "compact_boundary":
				c.compacted = n
			case e.Type == "user" || e.Type == "assistant":
				c.tip = e.UUID
			}
		}
		if errors.Is(err, io.EOF) {
			return c, nil
		}
		if err != nil {
			return c, err
		}
	}
}

// boundedLine reads a line without its end, failing with errLongLine on
// one longer than limit.
func boundedLine(r *bufio.Reader, limit int) ([]byte, error) {
	var out []byte
	for {
		part, err := r.ReadSlice('\n')
		if len(out)+len(part) > limit+1 {
			return nil, errLongLine
		}
		out = append(out, part...)
		if err != bufio.ErrBufferFull {
			if len(out) > 0 && out[len(out)-1] == '\n' {
				out = out[:len(out)-1]
			}
			return out, err
		}
	}
}
