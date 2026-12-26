// Package refs reads and writes the tags that carry structure through text
// agents read and write.
//
// <vandra-ref uri="…" title="…" agent="…" project="…" node="…"/> names what
// a vandra URI names, with what it was called when written. It only
// describes: its other attributes are the writer's words, never used to
// route, authorise, or choose what to read.
//
// <vandra-start uri="…" provider="…" model="…" effort="…" cwd="…"
// provider-name="…" project="…" node="…"/> asks for a session of an agent
// (an agent URI) to be started, with session_start's arguments.
//
// Grammar: "<" name 1*(1*ws key="value") *ws "/>", ws a space or tab, a key
// 1 to 32 of a-z and "-". Values escape exactly &amp; &quot; &lt; &gt; and
// &#124;, decoded once; any other "&", a raw < > or |, a control
// character, or invalid UTF-8 makes a tag invalid, as do a repeated key or
// an empty value. A whole tag is at most 4096 bytes; a uri 512 decoded, a
// cwd 1024, any other value 256. Text is scanned once, without regard to
// Markdown. A candidate starts at an opener followed by ws, "/" or the end;
// it ends just after the first "/>", or just before the first line break
// or "<", or at the end, cut to 4096 bytes. A candidate that is not a valid
// tag is literal text, and scanning resumes at its end. Only the first 64
// valid tags of a text count; later ones are literal.
package refs

import (
	"cmp"
	"strings"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/app/internal/uri"
)

// Name is which tag a Tag is.
type Name uint8

const (
	Ref Name = iota + 1
	Start
)

const (
	refOpener   = "<vandra-ref"
	startOpener = "<vandra-start"
	// MaxTag bounds a whole tag, encoded.
	MaxTag = 4096
	// MaxTags is how many tags of one text count.
	MaxTags   = 64
	maxURI    = 512
	maxCwd    = 1024
	maxValue  = 256
	maxKey    = 32
	ellipsis  = "…"
	allEscape = `&"<>|`
)

// Keys are a tag's keys in the order a writer gives them; a ref ignores
// others, a start refuses them.
var (
	RefKeys   = []string{"uri", "title", "agent", "project", "node"}
	StartKeys = []string{"uri", "provider", "model", "effort", "cwd", "provider-name", "project", "node"}
	// described are the values a writer may shorten.
	described = map[string]bool{"title": true, "agent": true, "project": true, "node": true, "provider-name": true}
)

// Tag is a valid tag. Attrs holds its known keys, decoded.
type Tag struct {
	Name  Name
	Attrs map[string]string
	// URI is the parsed uri; Unsupported marks a well-formed one of a kind
	// not known here, which is never compared.
	URI         uri.URI
	Unsupported bool
}

// Part is a run of literal text or a tag, with its source either way.
type Part struct {
	Source string
	Tag    *Tag
}

// Parse splits text into literal runs and tags. Joining the parts' sources
// gives back text.
func Parse(text string) []Part {
	var parts []Part
	literal := 0
	count := 0
	for i := 0; i < len(text); {
		j := strings.IndexByte(text[i:], '<')
		if j < 0 {
			break
		}
		start := i + j
		end, ok := candidate(text, start)
		if !ok {
			i = start + 1
			continue
		}
		if count < MaxTags {
			if t, valid := parseTag(text[start:end]); valid {
				if literal < start {
					parts = append(parts, Part{Source: text[literal:start]})
				}
				parts = append(parts, Part{Source: text[start:end], Tag: t})
				literal = end
				count++
			}
		}
		i = end
	}
	if literal < len(text) {
		parts = append(parts, Part{Source: text[literal:]})
	}
	return parts
}

// candidate reports where the candidate starting at text[start] ends, if
// an opener starts there.
func candidate(text string, start int) (int, bool) {
	rest := text[start:]
	var n int
	switch {
	case strings.HasPrefix(rest, refOpener):
		n = len(refOpener)
	case strings.HasPrefix(rest, startOpener):
		n = len(startOpener)
	default:
		return 0, false
	}
	if n < len(rest) && rest[n] != ' ' && rest[n] != '\t' && rest[n] != '/' {
		return 0, false
	}
	end := len(text)
	for k := start + 1; k < len(text); k++ {
		c := text[k]
		if c == '/' && k+1 < len(text) && text[k+1] == '>' {
			end = k + 2
			break
		}
		if c == '\n' || c == '\r' || c == '<' {
			end = k
			break
		}
	}
	if end-start > MaxTag {
		end = start + MaxTag
		for end > start && !utf8.RuneStart(text[end]) {
			end--
		}
	}
	return end, true
}

// parseTag reads s, a whole candidate.
func parseTag(s string) (*Tag, bool) {
	if !strings.HasSuffix(s, "/>") || !utf8.ValidString(s) {
		return nil, false
	}
	t := &Tag{Attrs: map[string]string{}}
	var rest string
	switch {
	case strings.HasPrefix(s, startOpener):
		t.Name, rest = Start, s[len(startOpener):len(s)-2]
	case strings.HasPrefix(s, refOpener):
		t.Name, rest = Ref, s[len(refOpener):len(s)-2]
	}
	seen := map[string]bool{}
	for {
		trimmed := strings.TrimLeft(rest, " \t")
		if trimmed == "" {
			break
		}
		if len(trimmed) == len(rest) {
			return nil, false
		}
		rest = trimmed
		eq := strings.IndexByte(rest, '=')
		if eq < 1 || eq > maxKey || !validKey(rest[:eq]) || len(rest) < eq+2 || rest[eq+1] != '"' {
			return nil, false
		}
		key := rest[:eq]
		rest = rest[eq+2:]
		q := strings.IndexByte(rest, '"')
		if q < 1 || seen[key] {
			return nil, false
		}
		seen[key] = true
		value, ok := decode(rest[:q])
		if !ok || len(value) > limit(key) {
			return nil, false
		}
		rest = rest[q+1:]
		if known(t.Name, key) {
			t.Attrs[key] = value
		} else if t.Name == Start {
			return nil, false
		}
	}
	u, err := uri.Parse(t.Attrs["uri"])
	switch {
	case err == nil:
		t.URI = u
	case t.Name == Ref && err == uri.ErrUnsupported:
		t.Unsupported = true
	default:
		return nil, false
	}
	if t.Name == Start && u.Kind != uri.KindAgent {
		return nil, false
	}
	return t, true
}

func validKey(k string) bool {
	for _, c := range []byte(k) {
		if (c < 'a' || c > 'z') && c != '-' {
			return false
		}
	}
	return true
}

func known(n Name, key string) bool {
	keys := RefKeys
	if n == Start {
		keys = StartKeys
	}
	for _, k := range keys {
		if k == key {
			return true
		}
	}
	return false
}

func limit(key string) int {
	switch key {
	case "uri":
		return maxURI
	case "cwd":
		return maxCwd
	}
	return maxValue
}

var entities = []struct{ name, char string }{
	{"&amp;", "&"}, {"&quot;", `"`}, {"&lt;", "<"}, {"&gt;", ">"}, {"&#124;", "|"},
}

// decode reads an encoded value, once, left to right.
func decode(v string) (string, bool) {
	var b strings.Builder
	for i := 0; i < len(v); {
		c := v[i]
		switch c {
		case '&':
			found := false
			for _, e := range entities {
				if strings.HasPrefix(v[i:], e.name) {
					b.WriteString(e.char)
					i += len(e.name)
					found = true
					break
				}
			}
			if !found {
				return "", false
			}
			continue
		case '<', '>', '|':
			return "", false
		}
		r, n := utf8.DecodeRuneInString(v[i:])
		if control(r) {
			return "", false
		}
		b.WriteString(v[i : i+n])
		i += n
	}
	return b.String(), true
}

func control(r rune) bool {
	return r < 0x20 || r == 0x7f || r >= 0x80 && r <= 0x9f
}

// Format writes a tag in its canonical form: keys in order, empty values
// left out, descriptions made one line and shortened to fit. It returns ""
// if the uri or an argument cannot be written whole.
func Format(name Name, attrs map[string]string) string {
	opener, keys := refOpener, RefKeys
	if name == Start {
		opener, keys = startOpener, StartKeys
	}
	var b strings.Builder
	b.WriteString(opener)
	for _, k := range keys {
		v := attrs[k]
		if described[k] {
			v = shorten(oneLine(v), maxValue)
		} else if len(v) > limit(k) || !utf8.ValidString(v) || strings.ContainsFunc(v, control) {
			return ""
		}
		if v == "" {
			if k == "uri" {
				return ""
			}
			continue
		}
		b.WriteString(" " + k + `="` + escaper.Replace(v) + `"`)
	}
	b.WriteString("/>")
	if b.Len() > MaxTag {
		return ""
	}
	return b.String()
}

var escaper = strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;", "|", "&#124;")

// oneLine makes s valid UTF-8 without controls, a run of them one space.
func oneLine(s string) string {
	s = strings.ToValidUTF8(s, "")
	return strings.TrimSpace(strings.Join(strings.FieldsFunc(s, control), " "))
}

// shorten cuts s to at most n bytes at a character, marking the cut.
func shorten(s string, n int) string {
	if len(s) <= n {
		return s
	}
	cut := n - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimRight(s[:cut], " ") + ellipsis
}

// Label is what a tag is called: a ref's title, project, node or agent,
// a start's model or agent, else its uri.
func (t *Tag) Label() string {
	a := t.Attrs
	if t.Name == Start {
		return cmp.Or(a["model"], t.URI.Agent)
	}
	return cmp.Or(a["title"], a["project"], a["node"], a["agent"], a["uri"])
}

// Title is text with each tag replaced by its label: for a title taken
// from a prompt, or a snippet.
func Title(text string) string {
	return project(text, func(t *Tag) string { return t.Label() })
}

// Searchable is text with each tag replaced by its label, project and
// node: what search indexes.
func Searchable(text string) string {
	return project(text, func(t *Tag) string {
		words := []string{t.Label()}
		for _, k := range []string{"project", "node"} {
			if v := t.Attrs[k]; v != "" && v != words[0] {
				words = append(words, v)
			}
		}
		return strings.Join(words, " ")
	})
}

func project(text string, f func(*Tag) string) string {
	if !strings.Contains(text, "<vandra-") {
		return text
	}
	var b strings.Builder
	for _, p := range Parse(text) {
		if p.Tag != nil {
			b.WriteString(f(p.Tag))
		} else {
			b.WriteString(p.Source)
		}
	}
	return b.String()
}
