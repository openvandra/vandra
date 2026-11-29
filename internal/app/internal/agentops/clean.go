package agentops

import "io"

// cleaner passes output on without terminal controls: escape sequences
// and control characters but newlines and tabs. A carriage return, as a
// progress bar redraws its line with, ends a line.
type cleaner struct {
	w     io.Writer
	state uint8 // 0 text, 1 after ESC, 2 in a CSI sequence, 3 in an OSC string
	// cr is set after a carriage return, which a newline then goes with.
	cr bool
}

func (c *cleaner) Write(p []byte) (int, error) {
	out := make([]byte, 0, len(p))
	for _, b := range p {
		switch c.state {
		case 1:
			switch b {
			case '[':
				c.state = 2
			case ']':
				c.state = 3
			default:
				c.state = 0
			}
			continue
		case 2:
			if b >= 0x40 && b <= 0x7e {
				c.state = 0
			}
			continue
		case 3:
			switch b {
			case 0x07:
				c.state = 0
			case 0x1b:
				c.state = 1
			}
			continue
		}
		cr := c.cr
		c.cr = false
		switch {
		case b == 0x1b:
			c.state = 1
		case b == '\r':
			out = append(out, '\n')
			c.cr = true
		case b == '\n' && cr:
		case b == '\n' || b == '\t' || b >= 0x20 && b != 0x7f:
			out = append(out, b)
		}
	}
	if _, err := c.w.Write(out); err != nil {
		return 0, err
	}
	return len(p), nil
}
