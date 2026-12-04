package agentprocess

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
)

// TerminalSize decodes the dimensions common to the holder and the device.
func TerminalSize(b []byte) (uint16, uint16, bool) {
	if len(b) != 4 {
		return 0, 0, false
	}
	cols, rows := binary.BigEndian.Uint16(b), binary.BigEndian.Uint16(b[2:])
	return cols, rows, cols >= 2 && cols <= 320 && rows >= 2 && rows <= 120
}

func (h *Held) Resize(cols, rows int) error {
	if cols < 2 || cols > 320 || rows < 2 || rows > 120 {
		return errors.New("invalid terminal dimensions")
	}
	var b [4]byte
	binary.BigEndian.PutUint16(b[:], uint16(cols))
	binary.BigEndian.PutUint16(b[2:], uint16(rows))
	return h.frame(frameResize, b[:])
}

type terminalScreen struct {
	*vt.Emulator
	lines []string
	modes map[ansi.Mode]bool
	dirty bool
	timer *time.Timer
}

func newTerminalScreen() *terminalScreen {
	t := &terminalScreen{Emulator: vt.NewEmulator(80, 24), modes: make(map[ansi.Mode]bool)}
	t.SetScrollbackSize(0)
	t.SetCallbacks(vt.Callbacks{EnableMode: func(m ansi.Mode) { t.mode(m, true) }, DisableMode: func(m ansi.Mode) { t.mode(m, false) }})
	return t
}

func (t *terminalScreen) mode(m ansi.Mode, on bool) {
	switch m {
	case ansi.ModeBracketedPaste, ansi.ModeCursorKeys, ansi.ModeMouseNormal, ansi.ModeMouseButtonEvent, ansi.ModeMouseAnyEvent, ansi.ModeMouseExtSgr:
		t.modes[m] = on
	}
}

// paint starts an attachment from the visible screen. Later writes replace
// only changed rows, independently of the CLI's saved cursor and alternate screen.
func (t *terminalScreen) paint(full bool) []byte {
	var b strings.Builder
	if full {
		b.WriteString("\x1bc")
	}
	lines := strings.Split(t.Render(), "\n")
	for i, line := range lines {
		if !full && i < len(t.lines) && line == t.lines[i] {
			continue
		}
		if full && line == "" {
			continue
		}
		fmt.Fprintf(&b, "\x1b[%d;1H\x1b[2K%s", i+1, line)
	}
	t.lines = lines
	for m, on := range t.modes {
		if on {
			b.WriteString(ansi.SetMode(m))
		} else {
			b.WriteString(ansi.ResetMode(m))
		}
	}
	pos := t.CursorPosition()
	fmt.Fprintf(&b, "\x1b[%d;%dH", pos.Y+1, pos.X+1)
	if t.CursorHidden() {
		b.WriteString("\x1b[?25l")
	} else {
		b.WriteString("\x1b[?25h")
	}
	t.dirty = false
	return []byte(b.String())
}

func (h *holder) resizeTerminal(b []byte) {
	cols, rows, ok := TerminalSize(b)
	h.mu.Lock()
	defer h.mu.Unlock()
	if !ok || h.terminal == nil || h.exit != nil {
		return
	}
	if err := h.pty.Resize(int(cols), int(rows)); err != nil {
		return
	}
	h.terminal.Resize(int(cols), int(rows))
	h.terminal.lines = nil
	h.terminalChanged()
}

// changed schedules at most one paint; detached and idle terminals do no rendering.
func (h *holder) terminalChanged() {
	t := h.terminal
	t.dirty = true
	if h.conn == nil || t.timer != nil {
		return
	}
	t.timer = time.AfterFunc(time.Second/30, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		t.timer = nil
		if h.conn != nil && t.dirty && h.exit == nil {
			h.send(frameOutput, t.paint(false))
		}
	})
}

func (h *holder) terminalReplies() {
	buf := make([]byte, 4096)
	for {
		n, err := h.terminal.Read(buf)
		if n > 0 {
			select {
			case h.input <- append([]byte(nil), buf[:n]...):
			default:
				// Closing the emulator unblocks a device query in the output reader.
				_ = h.terminal.Close()
				h.kill()
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func (h *holder) closeTerminal() {
	h.mu.Lock()
	if h.terminal.timer != nil {
		h.terminal.timer.Stop()
	}
	h.mu.Unlock()
	_ = h.terminal.Close()
}

func (h *holder) output(b []byte) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.terminal != nil {
		_, _ = h.terminal.Write(b)
		h.terminalChanged()
		return
	}
	h.keepOut(b)
	if h.conn != nil {
		h.send(frameOutput, b)
	}
}
