package exit

import (
	"errors"
	"io"
	"testing"
	"time"
)

// An answer whose requester's link dropped is kept only so long: still
// running, it is stopped, and what it kept is let go; nor is one answer
// let grow past its bound.
func TestAnAnswerNoOneFollowsIsStoppedAndForgotten(t *testing.T) {
	defer func(keep time.Duration) { KeepAnswersFor = keep }(KeepAnswersFor)
	KeepAnswersFor = 20 * time.Millisecond
	var s Answers
	a, start, err := s.join([32]byte{1}, 0, false, nil, 0)
	if err != nil || !start {
		t.Fatalf("start %v, err %v", start, err)
	}
	stopped := make(chan struct{})
	a.cancel = func() { close(stopped) }
	if err := s.add(a, []byte("synthetic"), false); err != nil {
		t.Fatal(err)
	}
	if err := s.add(a, make([]byte, maxAnswerBytes), false); !errors.Is(err, errAnswerTooLarge) {
		t.Fatalf("an answer past its bound: %v", err)
	}
	s.leave(a, false, false)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("an answer no one followed ran on")
	}
	if _, _, err := s.join([32]byte{1}, 1, true, nil, 0); !errors.Is(err, errAnswerGone) {
		t.Fatalf("resuming a forgotten answer: %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bytes != 0 || len(s.byKey) != 0 {
		t.Fatalf("kept %d bytes of %d answers", s.bytes, len(s.byKey))
	}
}

// The client can finish reading while the engine still accounts for usage.
func TestExitEarlyHalfClose(t *testing.T) {
	for _, sent := range []int{1, 2} {
		var s Answers
		key := [32]byte{1}
		a, _, err := s.join(key, 0, false, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, terminal := range []bool{false, true} {
			if err := s.add(a, []byte("event"), terminal); err != nil {
				t.Fatal(err)
			}
		}
		if err := (Server{}).left(&s, a, sent, io.EOF); err != nil {
			t.Fatal(err)
		}
		s.end(a, nil, true)
		next, start, err := s.join(key, 0, false, nil, 0)
		if err != nil || start != (sent == 2) {
			t.Fatalf("sent %d events, restarted %v: %v", sent, start, err)
		}
		s.leave(next, false, true)
	}
}
