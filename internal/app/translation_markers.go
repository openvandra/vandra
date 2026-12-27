package app

import (
	"errors"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/openvandra/vandra/internal/apppb"
)

// These are constant correction hints. Never echo a provider response into
// the instructions, a command error or a log.
var (
	markers            = regexp.MustCompile(`⟦[0-9]+⟧`)
	errExtraBrackets   = errors.New("do not add ⟦ ⟧")
	errMissingMarker   = errors.New("copy every numbered placeholder once, without changing its spelling or adding any")
	errJoinedMarker    = errors.New("separate placeholders from adjacent words and each other. Only a plural s may be attached")
	errEmptyLine       = errors.New("translate every nonempty source line on its own line. Do not omit a line")
	errChangedNumber   = errors.New("an original number is missing or changed. Keep the original digits, including repeats")
	errUntranslated    = errors.New("translate all remaining source-language prose")
	errChangedMarkdown = errors.New("keep the original Markdown structure and code blocks intact")
	errMessageReply    = errors.New("return only the translated text. Never start with <vandra-message, even after whitespace")
)

func sameLines(source, result string) bool {
	lines := strings.Split(result, "\n")
	for i, line := range strings.Split(source, "\n") {
		if strings.TrimSpace(line) != "" && (i >= len(lines) || strings.TrimSpace(lines[i]) == "") {
			return false
		}
	}
	return true
}

func wordByte(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_'
}

// Word boundaries apply to identifiers and paths, not to typography
// or to CJK scripts which do not normally separate words with spaces.
func wordLiteral(value string) bool {
	return value != "" && !strings.ContainsAny(value, "`\r\n") && (wordByte(value[0]) || wordByte(value[len(value)-1]))
}

func joinsWord(value, before, after string) bool {
	if !wordLiteral(value) {
		return false
	}
	before = strings.TrimRight(before, "\u200c\u200d")
	after = strings.TrimLeft(after, "\u200c\u200d")
	if len(before) > 0 && wordByte(before[len(before)-1]) {
		return true
	}
	if len(after) == 0 || !wordByte(after[0]) {
		return false
	}
	return after[0] != 's' || len(after) > 1 && wordByte(after[1])
}

// Only the category crosses the plugin boundary. Literal contents stay local.
func markerType(value string) string {
	v := strings.TrimSpace(value)
	switch {
	case value == "":
		return "attachment"
	case strings.HasPrefix(v, "`") || strings.HasPrefix(v, "~~~"):
		return "code"
	case strings.Contains(v, "://") || strings.HasPrefix(v, "www."):
		return "URL"
	case strings.ContainsAny(v, `/\`):
		return "path"
	case strings.HasPrefix(v, "@"):
		return "mention"
	case strings.Trim(v, "*_#|>~[]()!$-: ") == "" || strings.HasPrefix(v, "["):
		return "Markdown"
	default:
		return "identifier"
	}
}

// Remove invented pairs, including an outer pair around real markers.
// Leave numeric pairs and unmatched delimiters for strict validation.
func stripExtraBrackets(source, reply string) string {
	if !strings.Contains(reply, "⟦") || strings.ContainsAny(source, "⟦⟧") {
		return reply
	}
	var out strings.Builder
	at, depth := 0, 0
	open := false
	for i, c := range reply {
		if c != '⟦' && c != '⟧' {
			continue
		}
		piece := reply[at:i]
		if c == '⟦' {
			depth++
		} else {
			depth--
			if depth < 0 {
				return reply
			}
			number := strings.TrimSpace(piece)
			if open && number != "" && strings.Trim(number, "0123456789") == "" {
				piece = reply[at-len("⟦") : i+len("⟧")]
			}
		}
		out.WriteString(piece)
		open = c == '⟦'
		at = i + len("⟦")
	}
	if depth != 0 {
		return reply
	}
	out.WriteString(reply[at:])
	return out.String()
}

func protectSpans(s string, files []*apppb.Attachment, spans []textSpan, keepLines bool, placed *[]textSpan) (string, []string, func(string) (string, error)) {
	// A file positioned within a literal moves with that literal. An insertion
	// in prose needs a zero-width anchor instead.
	origin := make([]int, len(files))
	for i, f := range files {
		pos := min(int(f.At), len(s))
		for !textAt(s, pos) {
			pos--
		}
		origin[i] = pos
		if pos != 0 && pos != len(s) {
			spans = append(spans, textSpan{pos, pos})
		}
	}
	spans = sortedSpans(spans)
	types := make([]string, len(spans))
	rows := make([]int, len(spans))
	row := 0
	var masked strings.Builder
	at := 0
	for i, p := range spans {
		types[i] = markerType(s[p.start:p.end])
		row += strings.Count(s[at:p.start], "\n")
		rows[i] = row
		masked.WriteString(s[at:p.start])
		masked.WriteString("⟦" + strconv.Itoa(i) + "⟧")
		at = p.end
	}
	masked.WriteString(s[at:])
	source := masked.String()
	return source, types, func(reply string) (string, error) {
		if strings.TrimSpace(reply) == "" {
			return "", errEmptyLine
		}
		if !utf8.ValidString(reply) || len(reply) > 256<<10 {
			return "", errTranslation
		}
		found := markers.FindAllStringIndex(reply, -1)
		prose := markers.ReplaceAllString(reply, " ")
		if len(found) != len(spans) || strings.ContainsAny(prose, "⟦⟧") {
			if len(spans) == 0 {
				return "", errExtraBrackets
			}
			return "", errMissingMarker
		}
		original := markers.ReplaceAllString(source, " ")
		if strings.ContainsFunc(original, unicode.IsLetter) && !strings.ContainsFunc(prose, unicode.IsLetter) {
			return "", errUntranslated
		}
		if !sameNumbers(original, prose) {
			return "", errChangedNumber
		}
		seen := make([]bool, len(spans))
		offsets := make([]uint32, len(files))
		var restored []textSpan
		if placed != nil {
			restored = make([]textSpan, 0, len(spans))
		}
		var out strings.Builder
		last, line := 0, 0
		previous := ""
		for i, m := range found {
			key := reply[m[0]+len("⟦") : m[1]-len("⟧")]
			j, err := strconv.Atoi(key)
			if err != nil || j >= len(spans) || seen[j] || strconv.Itoa(j) != key {
				return "", errMissingMarker
			}
			seen[j] = true
			p := spans[j]
			value := s[p.start:p.end]
			gap := reply[last:m[0]]
			line += strings.Count(gap, "\n")
			multiline := strings.Contains(value, "\n")
			if (keepLines || multiline) && rows[j] != line {
				return "", errEmptyLine
			}
			if multiline && !keepLines {
				tail, _, _ := strings.Cut(s[p.end:], "\n")
				after, _, _ := strings.Cut(reply[m[1]:], "\n")
				if m[0] > 0 && reply[m[0]-1] != '\n' || strings.TrimSpace(tail) == "" && strings.TrimSpace(after) != "" {
					return "", errChangedMarkdown
				}
			}
			next := len(reply)
			if i+1 < len(found) {
				next = found[i+1][0]
			}
			if joinsWord(value, gap, reply[m[1]:next]) || wordLiteral(previous) && wordLiteral(value) && strings.Trim(gap, ".-_/\\\u200c\u200d") == "" {
				return "", errJoinedMarker
			}
			out.WriteString(gap)
			for k, pos := range origin {
				if pos > 0 && pos >= p.start && pos <= p.end {
					offsets[k] = uint32(out.Len() + pos - p.start)
				}
			}
			start := out.Len()
			out.WriteString(value)
			if placed != nil {
				restored = append(restored, textSpan{start, out.Len()})
			}
			last = m[1]
			previous = value
		}
		out.WriteString(reply[last:])
		result := out.String()
		if !sameLines(s, result) {
			return "", errEmptyLine
		}
		if len(result) > maxPrompt || strings.TrimSpace(result) == "" {
			return "", errTranslation
		}
		for i, f := range files {
			if origin[i] == len(s) {
				offsets[i] = uint32(out.Len())
			}
			f.At = offsets[i]
		}
		if placed != nil {
			*placed = restored
		}
		return result, nil
	}
}

// Exclude only original verbatim material from the second language check.
// Mentions and identifiers are deliberately checked after unmasking.
func visibleProse(s string, files []*apppb.Attachment) string {
	var b strings.Builder
	at := 0
	parts, _ := verbatimSpans(s, files)
	parts = append(parts, unicodePaths(s)...)
	for _, part := range sortedSpans(parts) {
		b.WriteString(s[at:part.start])
		b.WriteByte(' ')
		at = part.end
	}
	b.WriteString(s[at:])
	return b.String()
}

// Punctuation-separated identifiers (including Markdown reference
// labels) do not form a phrase in English.
var englishPhrase = regexp.MustCompile(`[A-Za-z]+[ \t]+[A-Za-z]+`)

func residual(prose, source, target string) bool {
	if sourceScriptRemains(prose, source, target) {
		return true
	}
	if baseLanguage(target) == "en" {
		return strings.ContainsFunc(prose, nonLatinLetter)
	}
	if baseLanguage(source) == "en" && baseLanguage(target) == "zh" {
		// English technical names are normal in Chinese. A sentence in
		// English with no Han translation is not.
		for _, line := range strings.FieldsFunc(prose, func(r rune) bool { return strings.ContainsRune("\n。！？!?", r) }) {
			if strings.ContainsFunc(line, func(r rune) bool { return unicode.Is(unicode.Han, r) }) {
				continue
			}
			if englishPhrase.MatchString(line) {
				return true
			}
		}
	}
	return false
}

// An apostrophe inside a word does not open a single-quoted label.
var quotedText = regexp.MustCompile(`“[^”\n]+”|‘[^’\n]+’|「[^」\n]+」|『[^』\n]+』|"[^"\n]+"|\B'[^'\n]+'`)

// Only the residual-language check ignores verbatim quoted wording. A
// translated label is fine too. Each source occurrence is usable once.
func withoutCopiedQuotes(original, reply string) string {
	if !quotedText.MatchString(original) {
		return reply
	}
	content := func(s string) string {
		_, left := utf8.DecodeRuneInString(s)
		_, right := utf8.DecodeLastRuneInString(s)
		return s[left : len(s)-right]
	}
	counts := map[string]int{}
	for _, q := range quotedText.FindAllString(original, -1) {
		counts[content(q)]++
	}
	return quotedText.ReplaceAllStringFunc(reply, func(q string) string {
		key := content(q)
		if counts[key] == 0 {
			return q
		}
		counts[key]--
		return " "
	})
}
