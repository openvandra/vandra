package main

import (
	"strings"
	"testing"
	"time"
	"unicode/utf16"
)

func TestSchtasksRunsTheNodeAtLoginWithoutAWindow(t *testing.T) {
	s := &schtasksService{
		service:  &service{exe: `C:\Program Files\Vandra\vandra.exe`, args: []string{"node", "--dir", `C:\Users\A B\vandra`}},
		home:     `C:\Users\A B`,
		username: `PC\A B`,
	}
	b := s.definition()
	if len(b) < 2 || b[0] != 0xff || b[1] != 0xfe {
		t.Fatal("not UTF-16 as schtasks reads it")
	}
	units := make([]uint16, (len(b)-2)/2)
	for i := range units {
		units[i] = uint16(b[2+2*i]) | uint16(b[3+2*i])<<8
	}
	def := string(utf16.Decode(units))
	for _, want := range []string{
		`<UserId>PC\A B</UserId>`,
		`<LogonType>InteractiveToken</LogonType>`,
		`<Command>` + conhost + `</Command>`,
		`<Arguments>--headless &#34;C:\Program Files\Vandra\vandra.exe&#34; service run node --dir &#34;C:\Users\A B\vandra&#34;</Arguments>`,
		`<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>`,
	} {
		if !strings.Contains(def, want) {
			t.Fatalf("lacks %s:\n%s", want, def)
		}
	}
}

func TestWindowsArgIsSplitAsGiven(t *testing.T) {
	for a, want := range map[string]string{
		`plain`:       `plain`,
		``:            `""`,
		`C:\a b\`:     `"C:\a b\\"`,
		`say "hi"`:    `"say \"hi\""`,
		`C:\no\space`: `C:\no\space`,
		`tail\\"q`:    `"tail\\\\\"q"`,
	} {
		if got := windowsArg(a); got != want {
			t.Errorf("%q: %s, want %s", a, got, want)
		}
	}
}

func TestSupervisedNodeIsStartedAgainUnlessItStops(t *testing.T) {
	statuses := []int{updatedStatus, 1, 0}
	started, waited := 0, 0
	start := func() (supervised, error) {
		status := statuses[started]
		started++
		return supervised{wait: func() int { return status }, stop: func() {}}, nil
	}
	after := func(time.Duration) <-chan time.Time {
		waited++
		c := make(chan time.Time, 1)
		c <- time.Time{}
		return c
	}
	if err := supervise(start, make(chan struct{}), after); err != nil {
		t.Fatal(err)
	}
	// At once after an update, after a while after failing, then no more.
	if started != 3 || waited != 1 {
		t.Fatalf("started %d times, waited %d", started, waited)
	}

	gone, stopped := make(chan struct{}), make(chan struct{})
	start = func() (supervised, error) {
		return supervised{wait: func() int { <-stopped; return 1 }, stop: func() { close(stopped) }}, nil
	}
	close(gone)
	if err := supervise(start, gone, after); err != nil {
		t.Fatal(err)
	}
	select {
	case <-stopped:
	default:
		t.Fatal("the Node runs on after its task")
	}
}
