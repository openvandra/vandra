package app

import "github.com/charmbracelet/x/ansi"

// A replay can start after the editor entered its alternate screen and
// enabled bracketed paste. Keep these settings independently of the tail.
type terminalModes struct {
	parser ansi.Parser
	// One-based byte offsets of the escape sequences. Zero means disabled.
	start, alternate, paste int64
}

func (m *terminalModes) init() {
	m.parser.SetParamsSize(32)
	m.parser.SetDataSize(1)
	m.parser.SetHandler(ansi.Handler{
		HandleEsc: func(cmd ansi.Cmd) {
			if cmd == 'c' {
				m.alternate, m.paste = 0, 0
			}
		},
		HandleCsi: func(cmd ansi.Cmd, params ansi.Params) {
			if cmd.Prefix() != '?' || cmd.Intermediate() != 0 || (cmd.Final() != 'h' && cmd.Final() != 'l') {
				return
			}
			var enabled int64
			if cmd.Final() == 'h' {
				enabled = m.start
			}
			for _, param := range params {
				switch ansi.DECMode(param.Param(0)) {
				case 47, ansi.ModeAltScreen, ansi.ModeAltScreenSaveCursor:
					m.alternate = enabled
				case ansi.ModeBracketedPaste:
					m.paste = enabled
				}
			}
		},
	})
}

func (m *terminalModes) track(data []byte, at int64) {
	for i, b := range data {
		if b == 0x1b || b == 0x9b {
			m.start = at + int64(i) + 1
		}
		m.parser.Advance(b)
	}
}

// Replaying a complete entry sequence twice would put the earlier shell
// output in the editor's alternate buffer.
func (m *terminalModes) restore(first int64) (prefix string, redraw bool) {
	if m.alternate != 0 && m.alternate <= first {
		prefix = ansi.SetModeAltScreenSaveCursor
		redraw = true
	}
	if m.paste != 0 && m.paste <= first {
		prefix += ansi.SetModeBracketedPaste
	}
	return prefix, redraw
}
