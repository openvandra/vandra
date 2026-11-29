package claude

import (
	"bufio"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestLongFrameIsSkippedNotFatal(t *testing.T) {
	in := "a\n" + strings.Repeat("x", maxFrame+1) + "\nb\n"
	r := bufio.NewReaderSize(strings.NewReader(in), 64<<10)
	for _, want := range []string{"a\n", "", "b\n"} {
		line, err := readFrame(r)
		if want == "" {
			if !errors.Is(err, errLongFrame) {
				t.Fatalf("long frame: %d bytes, %v", len(line), err)
			}
			continue
		}
		if err != nil || string(line) != want {
			t.Fatalf("got %q, %v; want %q", line, err, want)
		}
	}
	if _, err := readFrame(r); !errors.Is(err, io.EOF) {
		t.Fatalf("at the end: %v", err)
	}
}
