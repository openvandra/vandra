package app

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	extast "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Parsing only. The web client's existing Markdown component owns rendering.
var replyMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM),
	goldmark.WithParserOptions(parser.WithBlockParsers(
		util.Prioritized(replyFence{parser.NewFencedCodeBlockParser()}, 699),
	))).Parser()

// Goldmark's Lines omits both fence delimiters. Let the same parser
// decide where the fence opens and closes, even inside a container.
type replyFence struct{ parser.BlockParser }

const fenceRange = "reply-fence-range"

func (f replyFence) Open(parent ast.Node, r text.Reader, pc parser.Context) (ast.Node, parser.State) {
	_, line := r.PeekLine()
	node, state := f.BlockParser.Open(parent, r, pc)
	if node != nil {
		node.SetAttributeString(fenceRange, &textSpan{line.Start - line.Padding + pc.BlockOffset(), line.Stop})
	}
	return node, state
}

func (f replyFence) Continue(n ast.Node, r text.Reader, pc parser.Context) parser.State {
	_, line := r.PeekLine()
	span, _ := n.AttributeString(fenceRange)
	span.(*textSpan).end = line.Stop
	return f.BlockParser.Continue(n, r, pc)
}

// Keep the outer prefix and final line break visible. Everything in
// between, including embedded list markers, is a single literal.
func opaqueRange(n ast.Node, s string) textSpan {
	var p textSpan
	if v, ok := n.AttributeString(fenceRange); ok {
		p = *v.(*textSpan)
	} else if lines := n.Lines(); lines.Len() > 0 {
		p = textSpan{lines.At(0).Start, lines.At(lines.Len() - 1).Stop}
		if h, ok := n.(*ast.HTMLBlock); ok && h.HasClosure() {
			p.end = h.ClosureLine.Stop
		}
	}
	p.end = p.start + len(strings.TrimSuffix(strings.TrimSuffix(s[p.start:p.end], "\n"), "\r"))
	return p
}

func withoutSpans(s string, blocks []textSpan) string {
	if len(blocks) == 0 {
		return s
	}
	var out strings.Builder
	at := 0
	for _, b := range blocks {
		out.WriteString(s[at:b.start])
		out.WriteByte(' ')
		at = b.end
	}
	out.WriteString(s[at:])
	return out.String()
}

// A block can be a list, a table or a quote with several paragraphs.
// Its first line may start before the first text (e.g. a list marker).
func blockStart(b ast.Node, src []byte) int {
	start := -1
	_ = ast.Walk(b, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if !enter {
			return ast.WalkContinue, nil
		}
		if f, ok := n.(*ast.FencedCodeBlock); ok {
			if f.Info != nil {
				start = f.Info.Segment.Start
			} else if lines := f.Lines(); lines.Len() > 0 {
				start = max(0, bytes.LastIndexByte(src[:lines.At(0).Start], '\n'))
			}
		} else if n.Type() == ast.TypeBlock && n.Lines().Len() > 0 {
			start = n.Lines().At(0).Start
		} else if t, ok := n.(*ast.Text); ok {
			start = t.Segment.Start
		}
		if start >= 0 {
			return ast.WalkStop, nil
		}
		return ast.WalkContinue, nil
	})
	if start < 0 {
		return -1
	}
	return bytes.LastIndexByte(src[:start], '\n') + 1
}

func paragraphEnds(s string, final bool) []int {
	src := []byte(s)
	doc := replyMarkdown.Parse(text.NewReader(src))
	var ends []int
	for b := doc.FirstChild(); b != nil; b = b.NextSibling() {
		if b.PreviousSibling() == nil {
			continue
		}
		start := blockStart(b, src)
		if start <= 0 || len(ends) > 0 && start <= ends[len(ends)-1] {
			continue
		}
		// Avoid committing a line that could still become part of a table
		// or setext heading when the last line is only a few tokens long.
		if !final && !bytes.Contains(src[start:], []byte("\n")) && !blankEnd(s[:start]) && b.PreviousSibling().Kind() != ast.KindHeading {
			continue
		}
		ends = append(ends, start)
	}
	// A blank line can still belong to a loose list or an open fence.
	last := doc.LastChild()
	if final || last != nil && (last.Kind() == ast.KindHeading && strings.HasSuffix(s, "\n") ||
		blankEnd(s) && (last.Kind() == ast.KindParagraph || last.Kind() == extast.KindTable)) {
		if len(ends) == 0 || ends[len(ends)-1] != len(s) {
			ends = append(ends, len(s))
		}
	}
	return ends
}

func blankEnd(s string) bool {
	if !strings.HasSuffix(s, "\n") {
		return false
	}
	prev := strings.LastIndexByte(s[:len(s)-1], '\n')
	return prev >= 0 && strings.TrimSpace(s[prev+1:]) == ""
}

// Text fragments can still contain escapes, entities and punctuation
// that carry meaning for the client renderer. Keep them in the template.
var markdownPunctuation = regexp.MustCompile(`[|*_~#\[\]$\\` + "\x60" + `]|&(?:#\d+|#x[\da-fA-F]+|[A-Za-z]+);|(?i:www\.)[^\s<>]+`)

// Definitions may arrive in a later block. Keep shortcut, collapsed and
// explicit reference ids stable even before the parser knows their targets.
var taskPrefix = regexp.MustCompile(`^(?:[ \t>]*)(?:[-*+]|[0-9]{1,9}[.)])[ \t]+$`)
var bracketLabel = regexp.MustCompile(`!?\[[^\[\]]+\]`)

func referenceLabels(s string) [][2]int {
	var labels [][2]int
	for _, m := range bracketLabel.FindAllStringIndex(s, -1) {
		after := s[m[1]:]
		if tag := s[m[0]:m[1]]; tag == "[ ]" || tag == "[x]" || tag == "[X]" {
			start := strings.LastIndexByte(s[:m[0]], '\n') + 1
			if taskPrefix.MatchString(s[start:m[0]]) {
				continue
			}
		}
		if strings.HasPrefix(after, "(") || strings.HasPrefix(after, "[") && !strings.HasPrefix(after, "[]") && s[m[0]] != '!' {
			continue
		}
		labels = append(labels, [2]int{m[0], m[1]})
	}
	return labels
}

type markdownTemplate struct {
	fixed  []textSpan
	shape  []ast.NodeKind
	inline []inlineBlock
	lines  []proseLine
	opaque []textSpan
}

// Outside prose leaves, keep the Markdown skeleton visible. A single
// parser gap can contain a whole code cell, a row break and a list marker.
// Never turn that gap into one placeholder across lines.
var layoutPrefix = regexp.MustCompile(`^(?:[ \t>|#*_:=+-]|[0-9]{1,9}[.)][ \t]+|\[[ xX]\][ \t]+)*`)

func (plan *markdownTemplate) syntaxGap(s string, start, end int) {
	if start >= end {
		return
	}
	gap := s[start:end]
	for line := range strings.SplitSeq(gap, "\n") {
		pos := start
		start += len(line) + 1
		layout := layoutPrefix.FindString(line)
		value := strings.TrimRight(line[len(layout):], " \t\r|*_")
		pos += len(layout)
		switch {
		case value == "" || value == "[" || value == "]" || value == "~~":
			continue
		case strings.HasPrefix(value, "](") && strings.HasSuffix(value, ")"):
			// Translate the link label and keep the destination opaque.
			pos += 2
			value = value[2 : len(value)-1]
		}
		if len(value) > 0 {
			plan.fixed = append(plan.fixed, textSpan{pos, pos + len(value)})
		}
	}
}

func (plan *markdownTemplate) references(s string, start, end int) {
	for _, label := range referenceLabels(s[start:end]) {
		plan.fixed = append(plan.fixed, textSpan{start + label[0], start + label[1]})
	}
}

func markdownParts(s, language string) markdownTemplate {
	source := []byte(s)
	doc := replyMarkdown.Parse(text.NewReader(source))
	var plan markdownTemplate
	var leaves []textSpan
	_ = ast.Walk(doc, func(n ast.Node, enter bool) (ast.WalkStatus, error) {
		if t, ok := n.(*ast.Text); ok {
			if !enter || t.IsRaw() {
				return ast.WalkContinue, nil
			}
			start, end := t.Segment.Start, t.Segment.Stop
			// Goldmark can split a single identifier at an underscore.
			if n := len(leaves); n > 0 && leaves[n-1].end == start {
				leaves[n-1].end = end
			} else if start < end && end <= len(s) {
				leaves = append(leaves, textSpan{start, end})
			}
			return ast.WalkContinue, nil
		}
		if n.Type() == ast.TypeInline {
			switch n.(type) {
			case *ast.CodeSpan, *ast.Image, *ast.AutoLink, *ast.RawHTML:
				if enter {
					return ast.WalkSkipChildren, nil
				}
			}
			return ast.WalkContinue, nil
		}
		if !enter {
			plan.shape = append(plan.shape, 0)
			return ast.WalkContinue, nil
		}
		plan.shape = append(plan.shape, n.Kind())
		switch n.Kind() {
		case ast.KindFencedCodeBlock, ast.KindCodeBlock, ast.KindHTMLBlock:
			p := opaqueRange(n, s)
			if p.end > p.start {
				plan.opaque = append(plan.opaque, p)
				plan.fixed = append(plan.fixed, p)
				leaves = append(leaves, p)
			}
			return ast.WalkSkipChildren, nil
		case extast.KindTableCell:
			if lines := n.Lines(); lines.Len() > 0 {
				start := lines.At(0).Start
				leaves = append(leaves, textSpan{start, start})
			}
			fallthrough
		case ast.KindHeading, ast.KindParagraph, ast.KindTextBlock:
			plan.block(n, source)
		}
		return ast.WalkContinue, nil
	})
	cursor, opaque := 0, 0
	for _, span := range leaves {
		start, end := span.start, span.end
		plan.syntaxGap(s, cursor, start)
		if opaque < len(plan.opaque) && span == plan.opaque[opaque] {
			opaque++
			cursor = end
			continue
		}
		leaf := s[start:end]
		parts, open := verbatimSpans(leaf, nil)
		if open != "" {
			parts = append(parts, textSpan{len(leaf) - len(open), len(leaf)})
		}
		for _, part := range literalSpans(leaf, language, parts) {
			plan.fixed = append(plan.fixed, textSpan{start + part.start, start + part.end})
		}
		for _, m := range markdownPunctuation.FindAllStringIndex(leaf, -1) {
			plan.syntaxGap(s, start+m[0], start+m[1])
		}
		cursor = end
	}
	plan.syntaxGap(s, cursor, len(s))
	// A bracket in a code example cannot complete a prose reference.
	at := 0
	for _, p := range plan.opaque {
		plan.references(s, at, p.start)
		at = p.end
	}
	plan.references(s, at, len(s))
	plan.fixed = sortedSpans(plan.fixed)
	return plan
}

func (src markdownTemplate) mask(s string, prose *string) (string, []string, func(string) (string, error)) {
	src.indexCells(s, src.fixed)
	var placed []textSpan
	masked, types, restore := protectSpans(s, nil, src.fixed, true, &placed)
	return masked, types, func(reply string) (string, error) {
		result, err := restore(reply)
		if err != nil {
			return "", err
		}
		if strings.HasPrefix(strings.TrimSpace(reply), "/") && !strings.HasPrefix(strings.TrimSpace(masked), "/") {
			return "", errChangedMarkdown
		}
		dst := markdownParts(result, "")
		// Match only restored source placeholders so translated prose like "3 次/天" does not add a cell literal.
		dst.indexCells(result, placed)
		*prose = withoutSpans(result, dst.opaque)
		return src.reconcile(s, result, dst)
	}
}

// A published streaming prefix ends at a complete line. A later parse can
// lose that boundary when the next node has no source lines (e.g. a rule
// or an empty fence). Never translate the published part a second time.
func stablePrefix(s, prefix string, ends []int) bool {
	if !strings.HasPrefix(s, prefix) {
		return false
	}
	if strings.HasSuffix(prefix, "\n") {
		return true
	}
	i, _ := slices.BinarySearch(ends, len(prefix))
	return i < len(ends) && strings.TrimSpace(s[len(prefix):ends[i]]) == ""
}
