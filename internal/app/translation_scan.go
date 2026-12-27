package app

import "strings"

// Only a scheduling hint. Goldmark decides whether a block is complete.
// Scan new complete lines once, including when one token ends a fence
// and the next starts a paragraph. Do not reparse every line of code.
type replyScan struct {
	line, read, scheduled int
	fence                 string
	afterBreak            bool
}

func (s *replyScan) ready(body string) bool {
	wake := s.scheduled == 0
	for s.line < len(body) {
		if s.afterBreak {
			wake = true
			s.afterBreak = false
		}
		i := strings.IndexByte(body[s.read:], '\n')
		if i < 0 {
			s.read = len(body)
			break
		}
		end := s.read + i
		line := strings.TrimSpace(body[s.line:end])
		s.line = end + 1
		s.read = s.line
		if s.fence != "" {
			if strings.HasPrefix(line, s.fence) && strings.Trim(line, s.fence[:1]) == "" {
				s.fence = ""
				s.afterBreak = true
			}
			continue
		}
		switch {
		case strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~"):
			s.fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
			wake = true
		case line == "":
			wake = true
			s.afterBreak = true
		case strings.HasPrefix(line, "#"):
			wake = true
		}
	}
	// Revisit other growing constructs (notably lists and tables)
	// at geometric intervals, even if no separator has appeared.
	if !wake && (s.fence != "" || len(body) < 2*s.scheduled) {
		return false
	}
	s.scheduled = len(body)
	return true
}
