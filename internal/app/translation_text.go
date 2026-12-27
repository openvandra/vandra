package app

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/apppb"
)

var errTranslation = errors.New("translation failed")
var errUnclosedFence = errors.New("unclosed code fence")

// Bare literals stop at a change of script. Neither tool names nor
// ordinary numbers are special. An alphanumeric filename needs a letter.
var literal = regexp.MustCompile(`[A-Za-z][\w+.-]*://[!-~]+|[\w.+-]*@[\w./-]+|(?:[\w.~:-]*[/\\])[!-~]*|[\w-]+(?:\.[\w-]+)+|[a-zA-Z]\w*\(\)|[a-zA-Z]+[A-Z][a-zA-Z]*\w*|[a-zA-Z]\w*(?:-\w+)+|\w*_\w*|[⟦⟧]`)

var shortAcronym = regexp.MustCompile(`^[A-Z]{2,5}$`)
var numberedID = regexp.MustCompile(`#?(?:[a-zA-Z]+[0-9]|[0-9]+[a-zA-Z])[a-zA-Z0-9]*`)

var pathToken = regexp.MustCompile(`(?:[\pL\pM\pN_.~:+@%-]*[/\\])+[\pL\pM\pN_.~+@%-]*`)
var pathExtension = regexp.MustCompile(`\.[a-zA-Z0-9]+`)

func nonASCII(r rune) bool { return r > unicode.MaxASCII }

// At the beginning of a request the first component can itself be the
// instruction touching an absolute path. Require a separator in that case.
func ambiguousLeadingPath(text string, files []*apppb.Attachment) bool {
	text = strings.TrimLeftFunc(text, unicode.IsSpace)
	first, _ := utf8.DecodeRuneInString(text)
	if !unicode.Is(unicode.Han, first) {
		return false
	}
	path := pathToken.FindString(text)
	if path == "" || !strings.HasPrefix(text, path) {
		return false
	}
	slash := strings.IndexAny(path, `/\`)
	left, _ := utf8.DecodeLastRuneInString(path[:slash])
	if !unicode.Is(unicode.Han, left) || strings.Contains(path[:slash], ":") {
		return false
	}
	for _, f := range files {
		if f.Name == path {
			return false
		}
	}
	name := path[slash+1:]
	return strings.ContainsAny(name, `/\`) || pathExtension.MatchString(name) || len(name) > 0 && name[0] < 0x80
}

func unicodePaths(text string) []textSpan {
	var paths []textSpan
	for _, match := range pathToken.FindAllStringIndex(text, -1) {
		start, end := match[0], match[1]
		path := text[start:end]
		if !strings.ContainsFunc(path, nonASCII) || strings.Contains(path, "://") {
			continue
		}
		first, last := strings.IndexAny(path, `/\`), strings.LastIndexAny(path, `/\`)
		// Only an explicit prefix separates a path from adjacent prose.
		// A single slash between words can also mean "or".
		if prefix := path[:first]; strings.ContainsFunc(prefix, nonLatinLetter) {
			switch {
			case strings.HasSuffix(prefix, "."):
				start += len(strings.TrimRight(prefix, "."))
			case strings.HasSuffix(prefix, ":") && first >= 2 && prefix[first-2] < 0x80:
				start += first - 2
			case strings.Contains(prefix, ":"):
				start += strings.LastIndexByte(prefix, ':') + 1
			case first == last && !pathExtension.MatchString(path[last+1:]):
				continue
			}
			path = text[start:end]
			last = strings.LastIndexAny(path, `/\`)
		}
		name := path[last+1:]
		if ext := pathExtension.FindAllStringIndex(name, -1); len(ext) != 0 {
			stop := ext[len(ext)-1][1]
			if stop < len(name) && name[stop] >= 0x80 {
				end = start + last + 1 + stop
			}
		} else if len(name) > 0 && name[0] < 0x80 && strings.ContainsFunc(name, nonLatinLetter) && !strings.ContainsFunc(path[:last], nonASCII) {
			continue
		}
		if !strings.ContainsFunc(text[start:end], nonASCII) {
			continue
		}
		end = start + len(strings.TrimRight(text[start:end], "."))
		paths = append(paths, textSpan{start, end})
	}
	return paths
}

// A numeric pair is prose, not a path. Keep units next to their
// digits instead of turning e.g. MB into an identifier placeholder.
var numericPair = regexp.MustCompile(`^[0-9]+/[0-9]+$`)
var numericUnit = regexp.MustCompile(`(?i)^(?:[0-9]+(?:\.[0-9]+)?)?(?:[kmgtpe]i?b|(?:kilo|mega|giga|tera|peta|exa)bytes?|[kmgt]?hz|ns|us|ms|[swkmgtb]|million|thousand|billion|hundred)$`)

type textSpan struct{ start, end int }

func nonLatinLetter(r rune) bool { return unicode.IsLetter(r) && !unicode.Is(unicode.Latin, r) }

// Never guess the language of an incomplete paste. Accept only a
// simple fence header and unambiguous statements on every nonblank line.
// Closing the fence explicitly permits arbitrary code and comments.
var fenceTag = regexp.MustCompile(`^[A-Za-z0-9_+.#-]*$`)
var simpleStatement = regexp.MustCompile(`^(?:(?:return\s+|[A-Za-z_]\w*\s*:?=\s*)(?:nil|null|true|false|[0-9]+)|[A-Za-z_]\w*(?:\.\w+)*\([0-9]*\));?$`)

func obviousCode(open string) bool {
	header, body, _ := strings.Cut(open, "\n")
	tag := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(header), "`~"))
	if !fenceTag.MatchString(tag) || strings.TrimSpace(body) == "" {
		return false
	}
	for line := range strings.SplitSeq(body, "\n") {
		if line = strings.TrimSpace(line); line != "" && !simpleStatement.MatchString(line) {
			return false
		}
	}
	return true
}

// Only code and original file names can contain opaque source prose.
// An unpaired inline delimiter never consumes the rest of the line.
func verbatimSpans(s string, files []*apppb.Attachment) ([]textSpan, string) {
	var parts []textSpan
	fence := ""
	begin := 0
	for pos, line := 0, ""; pos < len(s); pos += len(line) {
		line = s[pos:]
		if i := strings.IndexByte(line, '\n'); i >= 0 {
			line = line[:i+1]
		}
		trim := strings.TrimLeftFunc(line, unicode.IsSpace)
		i := 0
		if fence != "" {
			if !strings.HasPrefix(trim, fence) {
				continue
			}
			// A pasted error often ends with a question on the closing line.
			i = len(line) - len(strings.TrimLeft(trim, fence[:1]))
			parts = append(parts, textSpan{begin, pos + i})
			fence = ""
		} else if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			run := trim[:len(trim)-len(strings.TrimLeft(trim, trim[:1]))]
			// A matching run on this line is an inline code delimiter.
			if run[0] != '`' || !strings.Contains(trim[len(run):], run) {
				fence, begin = run, pos
				continue
			}
		}
		for i < len(line) {
			j := strings.IndexByte(line[i:], '`')
			if j < 0 {
				break
			}
			j += i
			i = len(line) - len(strings.TrimLeft(line[j:], "`"))
			ticks := line[j:i]
			if k := strings.Index(line[i:], ticks); k >= 0 {
				i += k + len(ticks)
			}
			parts = append(parts, textSpan{pos + j, pos + i})
		}
	}
	for _, f := range files {
		if f.Name == "" {
			continue
		}
		for at := 0; at < len(s); {
			i := strings.Index(s[at:], f.Name)
			if i < 0 {
				break
			}
			i += at
			at = i + len(f.Name)
			parts = append(parts, textSpan{i, at})
		}
	}
	if fence != "" {
		if !obviousCode(s[begin:]) {
			return parts, s[begin:]
		}
		parts = append(parts, textSpan{begin, len(s)})
	}
	return parts, ""
}

// Prefer the longest literal at an offset. Do not join neighbours:
// adjacent placeholders need independent identities when the order changes.
func sortedSpans(spans []textSpan) []textSpan {
	slices.SortFunc(spans, func(a, b textSpan) int {
		if a.start == b.start {
			return b.end - a.end
		}
		return a.start - b.start
	})
	out := spans[:0]
	for _, p := range spans {
		if len(out) == 0 || p.start >= out[len(out)-1].end {
			out = append(out, p)
		}
	}
	return out
}

func literalSpans(s string, files []*apppb.Attachment) []textSpan {
	parts, open := verbatimSpans(s, files)
	parts = append(parts, unicodePaths(s)...)
	for _, match := range numberedID.FindAllStringIndex(s, -1) {
		if !numericUnit.MatchString(s[match[0]:match[1]]) {
			parts = append(parts, textSpan{match[0], match[1]})
		}
	}
	for _, match := range digits.FindAllStringIndex(s, -1) {
		start, end := match[0], match[1]
		if start > 0 && s[start-1] == '#' {
			parts = append(parts, textSpan{start - 1, end})
		} else if s[start] == '0' && end-start > 1 && !strings.ContainsAny(s[start:end], ".,") {
			left, _ := utf8.DecodeLastRuneInString(s[:start])
			right, _ := utf8.DecodeRuneInString(s[end:])
			if !unicode.IsLetter(left) && !unicode.IsDigit(left) && !unicode.IsLetter(right) && !unicode.IsDigit(right) {
				parts = append(parts, textSpan{start, end})
			}
		}
	}
	if open != "" {
		// Never send an unfinished code block to the processor.
		parts = append(parts, textSpan{len(s) - len(open), len(s)})
	}
	for _, m := range literal.FindAllStringIndex(s, -1) {
		body := s[m[0]:m[1]]
		if strings.Trim(body, "0123456789.") == "" {
			continue
		}
		// A prose sentence can end in a URL, a mention or a path.
		if !strings.HasSuffix(body, "/...") && !strings.HasSuffix(body, "()") {
			body = strings.TrimRight(body, ".,;:!?)>]\"'`")
		}
		if numericPair.MatchString(body) || shortAcronym.MatchString(body) {
			continue
		}
		if numericUnit.MatchString(body) {
			prefix := strings.TrimRight(s[:m[0]], " \t")
			if body[0] >= '0' && body[0] <= '9' || len(prefix) > 0 && prefix[len(prefix)-1] >= '0' && prefix[len(prefix)-1] <= '9' {
				continue
			}
		}
		if body != "" {
			parts = append(parts, textSpan{m[0], m[0] + len(body)})
		}
	}
	return sortedSpans(parts)
}

func maskText(s string, files []*apppb.Attachment) (string, []string, func(string) (string, error)) {
	return protectSpans(s, files, literalSpans(s, files), false, nil)
}

func baseLanguage(s string) string { base, _, _ := strings.Cut(s, "-"); return strings.ToLower(base) }

// Check only prose outside placeholders. Japanese uses Han as well as
// kana, so a Han phrase alone cannot distinguish those two languages.
func sourceScriptRemains(prose, source, target string) bool {
	src, dst := baseLanguage(source), baseLanguage(target)
	if src == dst {
		return false
	}
	switch src {
	case "zh":
		return dst != "ja" && strings.ContainsFunc(prose, func(r rune) bool { return unicode.Is(unicode.Han, r) })
	case "ja":
		return strings.ContainsFunc(prose, func(r rune) bool { return unicode.In(r, unicode.Hiragana, unicode.Katakana) })
	case "ko":
		return strings.ContainsFunc(prose, func(r rune) bool { return unicode.Is(unicode.Hangul, r) })
	}
	return false
}

var acronymWord = regexp.MustCompile(`\b[A-Z]{2,5}\b`)
var checkedItem = regexp.MustCompile(`(?m)^[ \t>]*(?:[-*+]|[0-9]{1,9}[.)])[ \t]+\[[xX]\](?:[ \t]+|$)`)

func needsTranslation(text, source, target string) bool {
	src, dst := baseLanguage(source), baseLanguage(target)
	if src == dst {
		return false
	}
	prose := markers.ReplaceAllString(text, " ")
	prose = acronymWord.ReplaceAllString(checkedItem.ReplaceAllString(prose, " "), " ")
	if !strings.ContainsFunc(prose, unicode.IsLetter) {
		return false
	}
	has := func(table *unicode.RangeTable) bool {
		return strings.ContainsFunc(prose, func(r rune) bool { return unicode.Is(table, r) })
	}
	switch dst {
	case "en":
		if has(unicode.Latin) && !strings.ContainsFunc(prose, nonLatinLetter) {
			switch src {
			case "zh", "ja", "ko", "ru", "ar", "hi", "el", "he", "th":
				return false
			}
		}
	case "zh":
		return !has(unicode.Han) || has(unicode.Hiragana) || has(unicode.Katakana) || has(unicode.Latin)
	case "ja":
		return !has(unicode.Hiragana) && !has(unicode.Katakana) || has(unicode.Latin)
	case "ko":
		return !has(unicode.Hangul) || has(unicode.Latin)
	case "ru":
		return !has(unicode.Cyrillic) || has(unicode.Latin)
	case "ar":
		return !has(unicode.Arabic) || has(unicode.Latin)
	}
	return true
}
