package refs

import (
	"encoding/json"
	"maps"
	"os"
	"strings"
	"testing"
)

type part struct {
	Literal     *string
	Tag         string
	Attrs       map[string]string
	Unsupported bool
}

var names = map[string]Name{"ref": Ref, "start": Start}

func TestVectors(t *testing.T) {
	b, err := os.ReadFile("../../../../testdata/vectors/refs/refs.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Parse []struct {
			Name, Text string
			Parts      []part
		}
		Format []struct {
			Name, Tag, Out string
			Attrs          map[string]string
		}
		Projections []struct{ Name, Text, Title, Search string }
	}
	if err := json.Unmarshal(b, &file); err != nil {
		t.Fatal(err)
	}
	for _, c := range file.Parse {
		got := Parse(c.Text)
		var joined strings.Builder
		for _, p := range got {
			joined.WriteString(p.Source)
		}
		if joined.String() != c.Text {
			t.Errorf("%s: parts do not join back to the text", c.Name)
		}
		if len(got) != len(c.Parts) {
			t.Errorf("%s: %d parts, want %d", c.Name, len(got), len(c.Parts))
			continue
		}
		for i, want := range c.Parts {
			p := got[i]
			if want.Literal != nil {
				if p.Tag != nil || p.Source != *want.Literal {
					t.Errorf("%s[%d]: %q (tag %v), want literal %q", c.Name, i, p.Source, p.Tag != nil, *want.Literal)
				}
				continue
			}
			if p.Tag == nil || p.Tag.Name != names[want.Tag] || !maps.Equal(p.Tag.Attrs, want.Attrs) || p.Tag.Unsupported != want.Unsupported {
				t.Errorf("%s[%d]: %+v, want %s %v", c.Name, i, p.Tag, want.Tag, want.Attrs)
			}
		}
	}
	for _, c := range file.Format {
		got := Format(names[c.Tag], c.Attrs)
		if got != c.Out {
			t.Errorf("%s: %q, want %q", c.Name, got, c.Out)
		}
		if got != "" {
			if p := Parse(got); len(p) != 1 || p[0].Tag == nil {
				t.Errorf("%s: does not read back", c.Name)
			} else if again := Format(p[0].Tag.Name, p[0].Tag.Attrs); again != got {
				t.Errorf("%s: reads back as %q", c.Name, again)
			}
		}
	}
	for _, c := range file.Projections {
		if got := Title(c.Text); got != c.Title {
			t.Errorf("%s: title %q, want %q", c.Name, got, c.Title)
		}
		if got := Searchable(c.Text); got != c.Search {
			t.Errorf("%s: search %q, want %q", c.Name, got, c.Search)
		}
	}
}

func TestInvalidUTF8IsLiteral(t *testing.T) {
	u := "vandra://networks/" + strings.Repeat("a", 52) + "/nodes/" + strings.Repeat("a", 26)
	text := `<vandra-ref uri="` + u + `" title="a` + "\xff" + `"/>`
	if p := Parse(text); len(p) != 1 || p[0].Tag != nil {
		t.Fatalf("%+v", p)
	}
	if got := Format(Ref, map[string]string{"uri": u, "title": "a\xffb"}); got != `<vandra-ref uri="`+u+`" title="ab"/>` {
		t.Fatal(got)
	}
}
