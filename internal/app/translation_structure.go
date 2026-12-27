package app

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark/ast"
	extast "github.com/yuin/goldmark/extension/ast"
)

type linkBinding struct{ label, target string }
type inlineBlock struct {
	tree  string
	lines int
	links []linkBinding
	refs  []linkBinding
}

func inlineText(parent ast.Node, source []byte) string {
	var text strings.Builder
	for child := parent.FirstChild(); child != nil; child = child.NextSibling() {
		switch node := child.(type) {
		case *ast.Text:
			text.Write(node.Value(source))
			if node.SoftLineBreak() {
				text.WriteByte('\n')
			}
		case *ast.String:
			text.Write(node.Value)
		case *ast.AutoLink:
			text.Write(node.Label(source))
		case *ast.RawHTML:
			text.Write(node.Segments.Value(source))
		default:
			text.WriteString(inlineText(node, source))
		}
	}
	return text.String()
}

// Sort siblings, never descendants of different parents. A link's target,
// for example, stays attached to the subtree that describes its label.
func (b *inlineBlock) children(parent ast.Node, source []byte) string {
	var parts []string
	for n := parent.FirstChild(); n != nil; n = n.NextSibling() {
		attr := ""
		switch v := n.(type) {
		case *ast.Text:
			for _, p := range markdownPunctuation.FindAll(v.Segment.Value(source), -1) {
				parts = append(parts, fmt.Sprintf("%q", p))
			}
			if v.HardLineBreak() {
				parts = append(parts, "break")
			}
			continue
		case *ast.Emphasis:
			attr = fmt.Sprint(v.Level)
		case *ast.Link:
			attr = fmt.Sprintf("%q %q", v.Destination, v.Title)
			b.links = append(b.links, linkBinding{inlineText(v, source), attr})
		case *ast.Image:
			attr = fmt.Sprintf("%q %q %q", v.Destination, v.Title, inlineText(v, source))
		case *ast.CodeSpan:
			attr = inlineText(v, source)
		case *ast.RawHTML:
			attr = string(v.Segments.Value(source))
		case *ast.AutoLink:
			attr = string(v.URL(source))
		case *extast.TaskCheckBox:
			attr = fmt.Sprint(v.IsChecked)
		}
		parts = append(parts, fmt.Sprintf("%d:%q(%s)", n.Kind(), attr, b.children(n, source)))
	}
	slices.Sort(parts)
	return strings.Join(parts, ",")
}

// Reordered links need an intact label/target pair. Where the label is
// translated too, the original target order is the only available anchor.
func sameInline(a, b inlineBlock) bool {
	return a.tree == b.tree && a.lines == b.lines && sameBindings(a.links, b.links) && sameBindings(a.refs, b.refs)
}

func sameBindings(a, b []linkBinding) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) < 2 {
		return len(a) == 0 || a[0].target == b[0].target
	}
	labels := map[string]bool{}
	pairs := map[linkBinding]int{}
	for _, link := range a {
		labels[link.label] = true
		pairs[link]++
	}
	for i, link := range b {
		if labels[link.label] {
			pairs[link]--
			if pairs[link] < 0 {
				return false
			}
		} else if a[i].target != link.target {
			return false
		}
	}
	return true
}

type proseLine struct {
	textSpan
	cell      bool
	protected []string
}

// A reference may still be plain text to Goldmark when its definition
// is in a later stream segment. Keep those label bindings too.
var referencePair = regexp.MustCompile(`\[([^\[\]\n]+)\]\[([^\[\]\n]+)\]`)

func (m *markdownTemplate) block(n ast.Node, source []byte) {
	var b inlineBlock
	b.tree = b.children(n, source)
	lines := n.Lines()
	b.lines = lines.Len()
	for i := 0; i < lines.Len(); i++ {
		seg := lines.At(i)
		end := seg.Stop
		for end > seg.Start && (source[end-1] == '\r' || source[end-1] == '\n') {
			end--
		}
		for _, pair := range referencePair.FindAllSubmatch(source[seg.Start:end], -1) {
			b.refs = append(b.refs, linkBinding{string(pair[1]), string(pair[2])})
		}
		m.lines = append(m.lines, proseLine{textSpan: textSpan{seg.Start, end}, cell: n.Kind() == extast.KindTableCell})
	}
	m.inline = append(m.inline, b)
}

// A table row can contain several independent inline scopes on one line.
func (m *markdownTemplate) indexCells(s string, spans []textSpan) {
	at := 0
	for i := range m.lines {
		cell := &m.lines[i]
		if !cell.cell {
			continue
		}
		cell.protected = nil
		for at < len(spans) && spans[at].start < cell.end {
			p := spans[at]
			if p.start >= cell.start {
				cell.protected = append(cell.protected, s[p.start:p.end])
			}
			at++
		}
		slices.Sort(cell.protected)
	}
}

var (
	pipePadding    = regexp.MustCompile(`[ \t]*\|[ \t]*`)
	tableDelimiter = regexp.MustCompile(`^[ \t>]*\|?:?-+:?(?:\|:?-+:?)*\|?[ \t]*\r?$`)
	dashRun        = regexp.MustCompile(`-+`)
)

func normalizeTableGap(s string) string {
	lines := strings.Split(pipePadding.ReplaceAllString(s, "|"), "\n")
	for i, line := range lines {
		if strings.Contains(line, "|") && tableDelimiter.MatchString(line) {
			cr := ""
			if strings.HasSuffix(line, "\r") {
				line, cr = line[:len(line)-1], "\r"
			}
			lines[i] = dashRun.ReplaceAllString(strings.TrimRight(line, " \t"), "-") + cr
		}
	}
	return strings.Join(lines, "\n")
}

// Compare the bytes between parsed inline ranges. Only table padding and
// delimiter dash counts may differ. Reuse the source gaps so the output
// keeps its original grid.
func (m *markdownTemplate) reconcile(s, result string, dst markdownTemplate) (string, error) {
	if !slices.Equal(m.shape, dst.shape) || !slices.EqualFunc(m.inline, dst.inline, sameInline) || len(m.lines) != len(dst.lines) {
		return "", errChangedMarkdown
	}
	var out strings.Builder
	left, right := 0, 0
	afterCell := false
	for i := 0; i <= len(m.lines); i++ {
		a, b := proseLine{textSpan: textSpan{len(s), len(s)}}, proseLine{textSpan: textSpan{len(result), len(result)}}
		if i < len(m.lines) {
			a, b = m.lines[i], dst.lines[i]
		}
		if a.start < left || b.start < right || a.cell != b.cell || (a.start == a.end) != (b.start == b.end) || !slices.Equal(a.protected, b.protected) {
			return "", errChangedMarkdown
		}
		x, y := s[left:a.start], result[right:b.start]
		if x != y && (!a.cell && !afterCell || normalizeTableGap(x) != normalizeTableGap(y)) {
			return "", errChangedMarkdown
		}
		out.WriteString(x)
		out.WriteString(result[b.start:b.end])
		left, right = a.end, b.end
		afterCell = a.cell
	}
	return out.String(), nil
}
