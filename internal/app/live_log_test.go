package app

import (
	"fmt"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// liveReader folds a live log as a client does, from where it last read.
type liveReader struct {
	epoch [16]byte
	next  uint64
	order []string
	items map[string]*apppb.Item
	// bytes counts what it read.
	bytes int
}

func (r *liveReader) read(t *testing.T, ls *liveLogs) {
	t.Helper()
	for {
		p, err := ls.ReadLog(t.Context(), keywire.Peer{}, liveLog(sid), r.next, 1024, 1<<20)
		if err != nil {
			t.Fatal(err)
		}
		if p.Epoch != r.epoch || r.next < p.Start || r.next > p.Head {
			r.epoch, r.next, r.order, r.items = p.Epoch, p.Start, nil, map[string]*apppb.Item{}
			continue
		}
		if len(p.Entries) == 0 {
			return
		}
		for _, b := range p.Entries {
			r.bytes += len(b)
			e := &apppb.LiveEntry{}
			if err := proto.Unmarshal(b, e); err != nil {
				t.Fatal(err)
			}
			switch c := e.GetChange().(type) {
			case *apppb.LiveEntry_Whole:
				if r.items[c.Whole.GetId()] == nil {
					r.order = append(r.order, c.Whole.GetId())
				}
				r.items[c.Whole.GetId()] = c.Whole
			case *apppb.LiveEntry_Append:
				it := r.items[c.Append.GetId()]
				if it == nil || uint64(len(liveText(it))) != c.Append.GetFrom() {
					t.Fatalf("append to %q at %d on what does not end there", c.Append.GetId(), c.Append.GetFrom())
				}
				it = proto.CloneOf(it)
				if a := it.GetAgent(); a != nil {
					a.Text += c.Append.GetText()
				} else if r := it.GetToolResult(); r != nil {
					r.Output += c.Append.GetText()
				} else {
					it.GetReasoning().Text += c.Append.GetText()
				}
				r.items[c.Append.GetId()] = it
			case *apppb.LiveEntry_Drop:
				delete(r.items, c.Drop)
				for i, id := range r.order {
					if id == c.Drop {
						r.order = append(r.order[:i], r.order[i+1:]...)
						break
					}
				}
			}
			r.next++
		}
	}
}

func (r *liveReader) shows() string {
	var b strings.Builder
	for _, id := range r.order {
		fmt.Fprintf(&b, "%s=%d:%.12q;", id, len(liveText(r.items[id])), liveText(r.items[id]))
	}
	return b.String()
}

// A reader that follows every change, one that reads now and then past
// checkpoints, and one that starts late all show what the Node holds, and
// a streamed reply costs the log its text, not its text again with each
// update.
func TestLiveLogConverges(t *testing.T) {
	ls := newLiveLogs()
	var every, slow, want liveReader
	put := func(it *apppb.Item, replaces string) {
		ls.put(sid, nil, it, replaces)
		every.read(t, ls)
	}
	text, thought := "", ""
	written := 0
	for i := range 1500 {
		text += fmt.Sprintf("%04d é ", i) + strings.Repeat("x", 1000)
		put(&apppb.Item{Id: "a", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text}}}, "")
		if i%3 == 0 {
			thought += "hm "
			put(&apppb.Item{Id: "r", Kind: &apppb.Item_Reasoning{Reasoning: &apppb.Reasoning{Text: thought}}}, "")
		}
		if i == 750 {
			// Rewritten, not grown: sent whole.
			text = "rewritten "
			put(&apppb.Item{Id: "a", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text}}}, "")
			put(&apppb.Item{Id: "c", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{Tool: "Bash"}}}, "")
		}
		if i%400 == 0 {
			slow.read(t, ls)
		}
		written += len(text)
	}
	put(&apppb.Item{Id: "c2", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{Tool: "Bash", Title: "ls"}}}, "c")
	ls.drop(sid, nil, "r")
	every.read(t, ls)
	slow.read(t, ls)
	want.read(t, ls)
	if want.shows() != "a="+fmt.Sprint(len(text))+":"+fmt.Sprintf("%.12q", text)+";c2=0:\"\";" {
		t.Fatalf("late reader shows %s", want.shows())
	}
	if every.shows() != want.shows() || slow.shows() != want.shows() {
		t.Fatalf("readers differ:\n every %s\n slow  %s\n late  %s", every.shows(), slow.shows(), want.shows())
	}
	l := ls.logs[sid]
	if total := l.start + uint64(len(l.entries)); total > 3000 || l.bytes > maxLiveLogBytes {
		t.Fatalf("log of %d entries, %d bytes kept", total, l.bytes)
	}
	if written < 300*maxLiveLogBytes || l.held == 0 {
		t.Fatalf("the stream did not pass a checkpoint: %d bytes written", written)
	}
	// Its turn over, the log is let go; one taken up again starts anew.
	ls.end(sid, nil)
	every.read(t, ls)
	if every.shows() != "" {
		t.Fatalf("ended log shows %s", every.shows())
	}
}

// A checkpoint that a change brings about starts the readers over, so one
// caught up to where it begins drops what the change dropped.
func TestLiveLogCheckpointStartsReadersOver(t *testing.T) {
	ls := newLiveLogs()
	var r liveReader
	ls.put(sid, nil, &apppb.Item{Id: "a", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{Tool: "Bash"}}}, "")
	text := ""
	grow := func(n int) {
		text += strings.Repeat("x", n)
		ls.put(sid, nil, &apppb.Item{Id: "b", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: text}}}, "")
	}
	l := ls.logs[sid]
	room := func() int { return max(maxLiveLogBytes, 2*l.held) - l.bytes }
	size := func(n int) int {
		b, _ := proto.Marshal(&apppb.LiveEntry{Change: &apppb.LiveEntry_Append{Append: &apppb.LiveAppend{Id: "b", From: uint64(len(text)), Text: strings.Repeat("x", n)}}})
		return len(b)
	}
	drop, _ := proto.Marshal(&apppb.LiveEntry{Change: &apppb.LiveEntry_Drop{Drop: "a"}})
	for room() > 2000 {
		grow(1000)
	}
	// Grown until the drop of a no longer fits.
	n := room()
	for size(n) > room()-1 {
		n--
	}
	grow(n)
	if room() >= len(drop) || l.held != 0 {
		t.Fatalf("set up wrong: room %d, a checkpoint of %d", room(), l.held)
	}
	r.read(t, ls)
	ls.drop(sid, nil, "a")
	r.read(t, ls)
	if want := fmt.Sprintf("b=%d:%.12q;", len(text), text); r.shows() != want {
		t.Fatalf("caught-up reader shows %s, want %s", r.shows(), want)
	}
}

// A turn that ends after the next one began leaves the next one's log as
// it is; the next one's first item starts its readers over without the
// last one's.
func TestLiveLogOfTheNextTurnOutlivesTheLastOne(t *testing.T) {
	ls := newLiveLogs()
	var r liveReader
	last, next := &turn{}, &turn{}
	ls.put(sid, last, &apppb.Item{Id: "old", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "done"}}}, "")
	r.read(t, ls)
	ls.put(sid, next, &apppb.Item{Id: "new", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: "go"}}}, "")
	ls.drop(sid, last, "new")
	ls.end(sid, last)
	r.read(t, ls)
	if r.shows() != `new=2:"go";` {
		t.Fatalf("after the last turn ended the reader shows %s", r.shows())
	}
	ls.end(sid, next)
	r.read(t, ls)
	if r.shows() != "" {
		t.Fatalf("after the next turn ended the reader shows %s", r.shows())
	}
}

// A turn with more live than its log may hold is refused rather than
// cut short, so that its readers follow every item in its rows: by the
// count of its items, or by their bytes as one of them grows.
func TestLiveLogRefusesATurnPastItsItems(t *testing.T) {
	read := func(ls *liveLogs) error {
		_, err := ls.ReadLog(t.Context(), keywire.Peer{}, liveLog(sid), 0, 10, 1<<20)
		return err
	}
	many := newLiveLogs()
	for i := range maxLiveItems + 1 {
		many.put(sid, nil, &apppb.Item{Id: fmt.Sprintf("c%03d", i), Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{Tool: "Bash"}}}, "")
	}
	if rejected(read(many)) != "full" {
		t.Fatalf("a turn past %d items read %v", maxLiveItems, read(many))
	}
	grown := newLiveLogs()
	text := func(n int) *apppb.Item {
		return &apppb.Item{Id: "a", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: strings.Repeat("x", n)}}}
	}
	grown.put(sid, nil, text(maxLiveItemBytes/2), "")
	grown.put(sid, nil, &apppb.Item{Id: "b", Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: strings.Repeat("y", maxLiveItemBytes/3)}}}, "")
	if err := read(grown); err != nil {
		t.Fatal(err)
	}
	grown.put(sid, nil, text(maxLiveItemBytes*2/3), "")
	if rejected(read(grown)) != "full" {
		t.Fatalf("a turn grown past %d bytes read %v", maxLiveItemBytes, read(grown))
	}
}

// A turn refused stays refused while it runs, however many others are.
func TestLiveLogRemembersEveryRefusedTurn(t *testing.T) {
	ls := newLiveLogs()
	item := &apppb.Item{Id: "a", Kind: &apppb.Item_ToolCall{ToolCall: &apppb.ToolCall{Tool: "Bash"}}}
	for i := range maxLiveLogs {
		ls.put(fmt.Sprintf("s%04d", i), &turn{}, item, "")
	}
	for i := range 2000 {
		ls.put(fmt.Sprintf("r%04d", i), &turn{}, item, "")
	}
	if _, err := ls.ReadLog(t.Context(), keywire.Peer{}, liveLog("r0000"), 0, 10, 1<<20); rejected(err) != "full" {
		t.Fatalf("the first refused turn read %v", err)
	}
}

// A session the Node cannot follow live within its bounds is refused, so
// that its readers follow its rows instead, until its turn ends.
func TestLiveLogRefusesPastItsBounds(t *testing.T) {
	ls := newLiveLogs()
	item := func(id string, n int) *apppb.Item {
		return &apppb.Item{Id: id, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: strings.Repeat("x", n)}}}
	}
	read := func(session string) error {
		_, err := ls.ReadLog(t.Context(), keywire.Peer{}, liveLog(session), 0, 10, 1<<20)
		return err
	}
	turns := map[string]*turn{}
	for i := range maxLiveLogs {
		s := fmt.Sprintf("s%03d", i)
		turns[s] = &turn{}
		ls.put(s, turns[s], item("a", 10), "")
	}
	over := &turn{}
	ls.put("over", over, item("a", 10), "")
	ls.put("over", over, item("a", 20), "")
	if rejected(read("over")) != "full" {
		t.Fatalf("a log past the count read %v", read("over"))
	}
	ls.end("s000", turns["s000"])
	ls.put("over", over, item("b", 10), "")
	if rejected(read("over")) != "full" {
		t.Fatal("a refused turn was taken up again before it ended")
	}
	ls.end("over", over)
	again := &turn{}
	ls.put("over", again, item("a", 10), "")
	if err := read("over"); err != nil {
		t.Fatalf("the next turn was refused: %v", err)
	}
	// Past the bytes all logs may hold together, the log that grows past
	// them is refused, and what it held let go.
	refused := ""
	for i := 1; i < maxLiveLogs && refused == ""; i++ {
		s := fmt.Sprintf("s%03d", i)
		ls.put(s, turns[s], item("big", maxLiveItemBytes/2), "")
		if rejected(read(s)) == "full" {
			refused = s
		}
	}
	if refused == "" || ls.total > maxLiveTotal {
		t.Fatalf("past the total: refused %q, %d bytes held", refused, ls.total)
	}
}

// A refusal passes, as a log does, to the turn that follows its turn
// again, and ends with it.
func TestLiveLogRefusalPassesToTheTurnFollowedAgain(t *testing.T) {
	ls := newLiveLogs()
	lost, again := &turn{}, &turn{}
	ls.refuse(sid, lost)
	ls.adopt(sid, again)
	ls.end(sid, again)
	if _, err := ls.ReadLog(t.Context(), keywire.Peer{}, liveLog(sid), 0, 10, 1<<20); err != nil || len(ls.refused) != 0 {
		t.Fatalf("after the turn followed again ended: %v, %d refused", err, len(ls.refused))
	}
}

// A command that prints far past what the turn's live log may hold keeps
// it followable: its running result keeps only its latest output, sent as
// what it adds, and readers show what the Node holds.
func TestLiveLogFollowsACommandThatPrintsMuch(t *testing.T) {
	ls := newLiveLogs()
	var every, late liveReader
	var out RunningOutput
	line := strings.Repeat("y", 99) + "\n"
	for range 3 * maxLiveItemBytes / len(line) {
		out.Add(line)
		ls.put(sid, nil, &apppb.Item{Id: "c/result", Kind: &apppb.Item_ToolResult{ToolResult: out.Result("c")}}, "")
		every.read(t, ls)
	}
	// Even one that sends it all at once.
	ls.put(sid, nil, &apppb.Item{Id: "d/result", Kind: &apppb.Item_ToolResult{ToolResult: &apppb.ToolResult{CallId: "d", Running: true, Output: strings.Repeat(line, maxLiveItemBytes/len(line)+1)}}}, "")
	every.read(t, ls)
	late.read(t, ls)
	if _, full := ls.refused[sid]; full {
		t.Fatal("the log was refused")
	}
	r := late.items["c/result"].GetToolResult()
	if !r.GetOutputHeadCut() || len(r.GetOutput()) > maxRunningOutput || !strings.HasSuffix(r.GetOutput(), line) {
		t.Fatalf("held %d bytes, cut %v", len(r.GetOutput()), r.GetOutputHeadCut())
	}
	if d := late.items["d/result"].GetToolResult(); !d.GetOutputHeadCut() || len(d.GetOutput()) > maxRunningOutput {
		t.Fatalf("held %d bytes of one sent whole", len(d.GetOutput()))
	}
	if every.shows() != late.shows() {
		t.Fatalf("readers differ:\n every %s\n late  %s", every.shows(), late.shows())
	}
	if printed := 4 * maxLiveItemBytes; every.bytes > 2*printed {
		t.Fatalf("read %d bytes of %d printed: output sent whole with each line", every.bytes, printed)
	}
}
