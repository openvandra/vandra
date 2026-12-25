package transcriptcache

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app"
)

func open(t *testing.T) (*Cache, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "cache.db")
	x, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = x.Close() })
	return x, path
}

func add(t *testing.T, x *Cache, f app.IndexedFile, entries ...app.Said) {
	t.Helper()
	if err := x.Add(f, entries); err != nil {
		t.Fatal(err)
	}
}

func found(t *testing.T, x *Cache, text string) string {
	t.Helper()
	hits, err := x.Search(context.Background(), text, 10, "")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, h := range hits {
		out = append(out, fmt.Sprintf("%s:%s/%s@%d×%d[%s|%s|%s]", h.Agent, h.Native, h.Item, h.At, h.Matches, h.Before, h.Match, h.After))
	}
	return strings.Join(out, " ")
}

func TestSearchFindsSessionsLatestFirst(t *testing.T) {
	x, _ := open(t)
	a := app.IndexedFile{Path: "/a.jsonl", Agent: "claude", Native: "s1", Pos: 10}
	b := app.IndexedFile{Path: "/b.jsonl", Agent: "codex", Native: "s2", Pos: 10}
	add(t, x, a,
		app.Said{Item: "1", At: 100, Text: "Deploy it to the cluster"},
		app.Said{Item: "2", At: 300, Text: "deployed:\nall good"},
	)
	add(t, x, b, app.Said{Item: "1", At: 200, Text: "把服务部署到集群"})
	for _, c := range []struct{ text, want string }{
		{"DEPLOY", "claude:s1/2@300×2[|deploy|ed: all good]"},
		{"部署到", "codex:s2/1@200×1[把服务|部署到|集群]"},
		// Shorter than the index takes.
		{"部署", "codex:s2/1@200×1[把服务|部署|到集群]"},
		{"de", "claude:s1/2@300×2[|de|ployed: all good]"},
		// Quotes and LIKE's own characters are only text.
		{`"%_`, ""},
		{"cluster", "claude:s1/1@100×1[Deploy it to the |cluster|]"},
		{"nowhere", ""},
	} {
		if got := found(t, x, c.text); got != c.want {
			t.Errorf("%q: %s, want %s", c.text, got, c.want)
		}
	}
}

func TestSearchKeepsAnItemsLatestTextAndForgetsAFile(t *testing.T) {
	x, path := open(t)
	f := app.IndexedFile{Path: "/a.jsonl", Agent: "claude", Native: "s1", Pos: 10, Size: 10, Mod: 1}
	add(t, x, f, app.Said{Item: "1", At: 100, Text: "first draft"})
	f.Pos = 20
	add(t, x, f, app.Said{Item: "1", At: 100, Text: "final words"})
	if got := found(t, x, "draft"); got != "" {
		t.Fatalf("replaced text still found: %s", got)
	}
	if got := found(t, x, "final"); got == "" {
		t.Fatal("latest text not found")
	}

	// What is kept outlives the process.
	if err := x.Close(); err != nil {
		t.Fatal(err)
	}
	x, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = x.Close() }()
	files, err := x.Files()
	if err != nil || files["/a.jsonl"] != f {
		t.Fatalf("files %v, %v", files, err)
	}
	if err := x.Forget("/a.jsonl"); err != nil {
		t.Fatal(err)
	}
	files, _ = x.Files()
	if got := found(t, x, "final"); got != "" || len(files) != 0 {
		t.Fatalf("forgotten file still there: %s %v", got, files)
	}
}

func TestSearchKeepsToAProjectBeforeItsLimit(t *testing.T) {
	x, _ := open(t)
	for i, f := range []app.IndexedFile{
		{Native: "in1", Project: "/repo"},
		{Native: "in2", Project: "/repo"},
		{Native: "out", Project: "/other"},
	} {
		f.Path, f.Agent, f.Pos = "/"+f.Native, "claude", 1
		add(t, x, f, app.Said{Item: "1", At: int64(100 * (i + 1)), Text: "deploy " + f.Native})
	}
	// The latest session is outside: the one found is the latest inside,
	// whether the index finds the text or every entry is looked through.
	for _, text := range []string{"deploy", "de"} {
		hits, err := x.Search(context.Background(), text, 1, "/repo")
		if err != nil || len(hits) != 1 || hits[0].Native != "in2" {
			t.Errorf("%q: %v, %v", text, hits, err)
		}
	}
	if hits, err := x.Search(context.Background(), "deploy", 10, "/none"); err != nil || len(hits) != 0 {
		t.Errorf("in no project: %v, %v", hits, err)
	}
}

func TestSnippetKeepsContextOnOneLine(t *testing.T) {
	long := strings.Repeat("a", 100)
	for _, c := range []struct{ body, text, want string }{
		{long + " NEEDLE " + long, "needle", "…" + strings.Repeat("a", 59) + " |NEEDLE| " + strings.Repeat("a", 59) + "…"},
		{"line one\n\nNeedle\tafter", "needle", "line one |Needle| after"},
		{"ǅemal", "ǆ", "|ǅ|emal"},
		{"nothing here", "absent", "||nothing here"},
	} {
		b, m, a := snippet(c.body, c.text)
		if got := b + "|" + m + "|" + a; got != c.want {
			t.Errorf("%.20q: %q, want %q", c.body, got, c.want)
		}
	}
}
