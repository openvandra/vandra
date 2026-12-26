package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	keywire "github.com/openvandra/keywire/go"
	"github.com/openvandra/keywire/go/state"
	"github.com/openvandra/vandra/internal/apppb"
	"google.golang.org/protobuf/proto"
)

// sayingAgent records "<id>\t<text>" lines, user messages unless the text
// starts with "agent:"; its subagents' files are <native>.sub.jsonl.
type sayingAgent struct{ meterAgent }

func (sayingAgent) Project(line []byte) ([]*apppb.Item, error) {
	id, text, ok := strings.Cut(string(line), "\t")
	if !ok {
		return nil, errors.New("bad line")
	}
	if said, ok := strings.CutPrefix(text, "agent:"); ok {
		return []*apppb.Item{{Id: id, AtMs: 1000, Kind: &apppb.Item_Agent{Agent: &apppb.AgentMessage{Text: said}}}}, nil
	}
	return []*apppb.Item{{Id: id, AtMs: 1000, Kind: &apppb.Item_User{User: &apppb.UserMessage{Text: text}}}}, nil
}

type searchFixture struct {
	t     *testing.T
	agent *sayingAgent
	app   *App
	ix    *indexer
}

func newSearchFixture(t *testing.T) *searchFixture {
	ag := &sayingAgent{meterAgent{listAgent: listAgent{dir: t.TempDir()}}}
	a := New(Offered{ID: "m", Name: "M", Agent: ag})
	openState(a, memStore())
	x := &memIndex{files: map[string]IndexedFile{}}
	a.SearchIndex = x
	return &searchFixture{t: t, agent: ag, app: a, ix: &indexer{x: x, files: map[string]IndexedFile{}}}
}

// memIndex is a SearchIndex in memory that finds text as it is written.
type memIndex struct {
	files map[string]IndexedFile
	said  []memSaid
}

type memSaid struct {
	Said
	agent, native, path string
}

func (x *memIndex) Files() (map[string]IndexedFile, error) { return maps.Clone(x.files), nil }

func (x *memIndex) Add(f IndexedFile, said []Said) error {
next:
	for _, s := range said {
		for i, old := range x.said {
			if old.agent == f.Agent && old.native == f.Native && old.Item == s.Item {
				x.said[i] = memSaid{s, f.Agent, f.Native, f.Path}
				continue next
			}
		}
		x.said = append(x.said, memSaid{s, f.Agent, f.Native, f.Path})
	}
	x.files[f.Path] = f
	return nil
}

func (x *memIndex) Forget(path string) error {
	x.said = slices.DeleteFunc(x.said, func(s memSaid) bool { return s.path == path })
	delete(x.files, path)
	return nil
}

func (x *memIndex) Search(_ context.Context, text string, limit int, project string) ([]Mention, error) {
	var out []Mention
	for _, s := range x.said {
		at := strings.Index(s.Text, text)
		if at < 0 || project != "" && x.files[s.path].Project != project {
			continue
		}
		m := Mention{Agent: s.agent, Native: s.native, Item: s.Item, At: s.At,
			Before: s.Text[:at], Match: text, After: s.Text[at+len(text):], Matches: 1}
		i := slices.IndexFunc(out, func(o Mention) bool { return o.Agent == m.Agent && o.Native == m.Native })
		switch {
		case i < 0:
			out = append(out, m)
		case m.At > out[i].At:
			m.Matches += out[i].Matches
			out[i] = m
		default:
			out[i].Matches++
		}
	}
	slices.SortStableFunc(out, func(a, b Mention) int { return int(b.At - a.At) })
	return out[:min(limit, len(out))], nil
}

func (f *searchFixture) write(name string, flag int, lines ...string) {
	f.t.Helper()
	file, err := os.OpenFile(filepath.Join(f.agent.dir, name+".jsonl"), os.O_WRONLY|os.O_CREATE|flag, 0o600)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if _, err := file.WriteString(strings.Join(lines, "")); err != nil {
		f.t.Fatal(err)
	}
}

func (f *searchFixture) pass() {
	f.t.Helper()
	if err := f.ix.pass(context.Background(), f.app); err != nil {
		f.t.Fatal(err)
	}
}

// find returns the sessions found for text, or the refusal.
func (f *searchFixture) find(text string) string {
	f.t.Helper()
	return f.ask(&apppb.Search{Text: text})
}

func (f *searchFixture) ask(q *apppb.Search) string {
	f.t.Helper()
	args, _ := proto.Marshal(q)
	b, err := searcher{f.app}.Query(context.Background(), keywire.Peer{}, args)
	var rej *state.Rejection
	if errors.As(err, &rej) {
		return rej.Code
	}
	if err != nil {
		f.t.Fatal(err)
	}
	var res apppb.SearchResults
	if err := proto.Unmarshal(b, &res); err != nil {
		f.t.Fatal(err)
	}
	var out []string
	for _, h := range res.GetHits() {
		out = append(out, fmt.Sprintf("%s:%s/%s×%d[%s|%s|%s]", h.GetAgent(), h.GetNative(), h.GetItem(), h.GetMatches(), h.GetBefore(), h.GetMatch(), h.GetAfter()))
	}
	return strings.Join(out, " ")
}

func TestSearchFindsWhatWasSaidAndFollowsTheFiles(t *testing.T) {
	f := newSearchFixture(t)
	f.write("s1", os.O_APPEND, "u1\tplease deploy the API\n", "a1\tagent:deployed it\n")
	// A subagent's own conversation is not searched.
	f.write("s1.sub", os.O_APPEND, "x1\tdeploy from a subagent\n")
	f.pass()
	if got, want := f.find("deploy"), "m:s1/u1×2[please |deploy| the API]"; got != want {
		t.Fatalf("got %s, want %s", got, want)
	}

	// What a file gains is found; an unfinished last line once it ends.
	f.write("s1", os.O_APPEND, "u2\tand the worker\n", "u3\thalf a li")
	f.pass()
	if got := f.find("worker"); got != "m:s1/u2×1[and the |worker|]" {
		t.Fatalf("grown: %s", got)
	}
	if got := f.find("half"); got != "" {
		t.Fatalf("unfinished line found: %s", got)
	}
	f.write("s1", os.O_APPEND, "ne\n")
	f.pass()
	if got := f.find("half a line"); got != "m:s1/u3×1[|half a line|]" {
		t.Fatalf("finished line: %s", got)
	}

	// A file written anew is read anew.
	f.write("s1", os.O_TRUNC, "u1\tsomething else\n")
	f.pass()
	if got := f.find("deploy"); got != "" {
		t.Fatalf("rewritten file still found: %s", got)
	}

	// While the agent cannot list its files, they are kept; once gone, not.
	f.agent.fail = true
	if err := os.Remove(filepath.Join(f.agent.dir, "s1.jsonl")); err != nil {
		t.Fatal(err)
	}
	f.pass()
	if got := f.find("something"); got == "" {
		t.Fatal("lost while the agent could not list its files")
	}
	f.agent.fail = false
	f.pass()
	if got := f.find("something"); got != "" {
		t.Fatalf("removed file still found: %s", got)
	}
}

func TestSearchGoesOnWhereItLeftOff(t *testing.T) {
	f := newSearchFixture(t)
	f.write("s1", os.O_APPEND, "u1\tfirst words\n")
	f.pass()
	// A new loop starts from what the index kept.
	files, err := f.ix.x.Files()
	if err != nil {
		t.Fatal(err)
	}
	if got := files[filepath.Join(f.agent.dir, "s1.jsonl")].Pos; got != int64(len("u1\tfirst words\n")) {
		t.Fatalf("kept position %d", got)
	}
	f.ix = &indexer{x: f.ix.x, files: files}
	f.write("s1", os.O_APPEND, "u2\tsecond words\n")
	f.pass()
	if got := f.find("words"); got != "m:s1/u2×2[|words|]" && got != "m:s1/u1×2[first |words|]" {
		t.Fatalf("got %s", got)
	}
}

func TestSearchRefusesWhatItCannotAnswer(t *testing.T) {
	f := newSearchFixture(t)
	for _, text := range []string{"", "   ", strings.Repeat("x", maxSearchText+1), "\xff"} {
		if got := f.find(text); got != "invalid" {
			t.Errorf("%.10q: %s", text, got)
		}
	}
	f.app.SearchIndex = nil
	if got := f.find("x"); got != "unavailable" {
		t.Errorf("no index: %s", got)
	}
}

func TestSearchKeepsToAProject(t *testing.T) {
	f := newSearchFixture(t)
	// None is among the Node's sessions or history. s1 ran in an agent's
	// worktree of /repo, s2 in /repo, named only once its file grew; s3
	// elsewhere.
	cwd := func(dir string) string { return `{"at":1,"model":"x","cwd":` + strconv.Quote(osPath(dir)) + `}` + "\n" }
	f.write("s1", os.O_APPEND, "u1\tdeploy s1\n", cwd("/repo/.claude/worktrees/a/src"))
	f.write("s2", os.O_APPEND, "u1\tdeploy s2\n")
	f.write("s3", os.O_APPEND, cwd("/other"), "u1\tdeploy s3\n")
	f.pass()
	f.write("s2", os.O_APPEND, cwd("/repo"))
	f.pass()
	got := strings.Fields(f.ask(&apppb.Search{Text: "deploy", Project: osPath("/repo")}))
	slices.Sort(got)
	if want := []string{"m:s1/u1×1[|deploy|", "m:s2/u1×1[|deploy|", "s1]", "s2]"}; !slices.Equal(got, want) {
		t.Fatalf("in /repo: %q", got)
	}
	if got := f.ask(&apppb.Search{Text: "deploy", Project: osPath("/none")}); got != "" {
		t.Fatalf("in a project without sessions: %s", got)
	}
	for _, project := range []string{"repo", "/repo/../other", "/repo/", "/" + strings.Repeat("x", maxPath)} {
		if got := f.ask(&apppb.Search{Text: "deploy", Project: project}); got != "invalid" {
			t.Errorf("%.20q: %s", project, got)
		}
	}
}

// What search keeps of a message is what it says: not another session's
// envelope around it, nor the addresses of the links in it.
func TestSearchTextIsWhatAMessageSays(t *testing.T) {
	from := "vandra://networks/" + strings.Repeat("a", 52) + "/nodes/" + strings.Repeat("b", 26) + "/sessions/" + strings.Repeat("c", 26)
	in := &apppb.Inbound{
		From: &apppb.MessageParty{Uri: from, Title: "Review roster"},
		Uri:  from + "/messages/" + strings.Repeat("d", 26),
		Kind: apppb.MessageKind_MESSAGE_KIND_ASK,
		Text: "Is the roster sync safe?",
	}
	cases := map[string]string{
		envelope(in, false): "Is the roster sync safe?",
		"See [Review roster](" + from + ") and [docs](https://x.example).": "See Review roster and [docs](https://x.example).",
		"plain words": "plain words",
	}
	for text, want := range cases {
		if got := searchText(text); got != want {
			t.Errorf("searchText(%q) = %q, want %q", text, got, want)
		}
	}
}

// A hit in an agent's session that a session of the Node continues names
// that session, which session.read then opens; one no session continues
// names none.
func TestASearchHitOpensWithSessionRead(t *testing.T) {
	f := newSearchFixture(t)
	f.write("s1", os.O_APPEND, "u1\tdeploy here\n")
	f.write("s2", os.O_APPEND, "u1\tdeploy elsewhere\n")
	f.pass()
	const id = "ccccccccccccccccccccccccca"
	if err := f.app.srv.Update(context.Background(), func(tx state.Tx) error {
		s := &apppb.Session{Id: id, Agent: "m", Native: "s1", Cwd: t.TempDir(), State: apppb.SessionState_SESSION_STATE_IDLE}
		if err := saveSession(tx, s); err != nil {
			return err
		}
		return f.app.bindNative(tx, s)
	}); err != nil {
		t.Fatal(err)
	}
	args, _ := proto.Marshal(&apppb.Search{Text: "deploy"})
	b, err := searcher{f.app}.Query(context.Background(), keywire.Peer{}, args)
	if err != nil {
		t.Fatal(err)
	}
	var res apppb.SearchResults
	if err := proto.Unmarshal(b, &res); err != nil {
		t.Fatal(err)
	}
	opened := 0
	for _, h := range res.GetHits() {
		switch h.GetNative() {
		case "s1":
			read, _ := proto.Marshal(&apppb.ReadSession{Id: h.GetSession()})
			b, err := sessionReader{f.app}.Query(context.Background(), keywire.Peer{}, read)
			var got apppb.SessionRead
			if err != nil || proto.Unmarshal(b, &got) != nil || got.GetSession().GetUri() != h.GetUri() || h.GetUri() == "" {
				t.Fatalf("hit %v does not open: %v %v", h, &got, err)
			}
			opened++
		case "s2":
			if h.GetSession() != "" || h.GetUri() != "" {
				t.Fatalf("a hit no session continues names %s", h.GetSession())
			}
		}
	}
	if opened != 1 {
		t.Fatalf("hits %v", res.GetHits())
	}

	// A token is told only of the sessions its scope reaches.
	for scope, names := range map[string]bool{"network": true, "project": false} {
		tok := &apppb.Token{Id: "0011223344556677", Scope: networkScope()}
		if scope == "project" {
			tok.Scope = &apppb.TokenScope{Kind: &apppb.TokenScope_Project{Project: &apppb.TokenProject{Dir: osPath("/elsewhere")}}}
		}
		ctx := withToken(context.Background(), tok)
		b, err := searcher{f.app}.Query(ctx, keywire.Peer{Key: tokenPeerKey(tok.GetId())}, args)
		if err != nil {
			t.Fatal(err)
		}
		var res apppb.SearchResults
		if err := proto.Unmarshal(b, &res); err != nil {
			t.Fatal(err)
		}
		for _, h := range res.GetHits() {
			if h.GetNative() == "s1" && (h.GetSession() != "") != names {
				t.Errorf("a %s token's hit names %q", scope, h.GetSession())
			}
		}
	}
}
