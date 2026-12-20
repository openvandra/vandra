package selfupdate

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// Windows refuses to move a file another process holds open a moment; a
// replace waits that out, and fails as it did for one held longer.
func TestAMoveWaitsOutABriefHoldOnly(t *testing.T) {
	for _, held := range []time.Duration{100 * time.Millisecond, time.Hour} {
		synctest.Test(t, func(t *testing.T) {
			start := time.Now()
			err := whenShared(func() error {
				if time.Since(start) < held {
					return errSharingViolation
				}
				return nil
			})
			took := time.Since(start)
			if held < time.Second && err != nil {
				t.Fatalf("held %v: %v", held, err)
			}
			if held > time.Second && !errors.Is(err, errSharingViolation) {
				t.Fatalf("held %v: %v", held, err)
			}
			if took >= time.Second {
				t.Fatalf("held %v: waited %v", held, took)
			}
		})
	}
	tries := 0
	other := errors.New("denied")
	if err := whenShared(func() error { tries++; return other }); err != other || tries != 1 {
		t.Fatalf("another failure was tried %d times: %v", tries, err)
	}
}
