package group

import (
	"errors"
	"strings"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/registrar"
)

// An entry the document takes, up to 64 KiB, is written whatever its
// encoding in the log adds; one past it is refused.
func TestAnEntryUpToItsBoundIsWritten(t *testing.T) {
	n := newNet(t, nodeA)
	n.form(voter(nodeA))
	n.leader()
	key := "big"
	value := strings.Repeat("\xff", registrar.MaxEntry-len(key))
	if res := n.mustPut(nodeA, key, value); res.Code != registrar.CodeOK {
		t.Fatalf("an entry at its bound: %+v", res)
	}
	if _, err := n.write(nodeA, put(key, value+"x")); !errors.Is(err, registrar.ErrFull) {
		t.Fatalf("an entry past its bound: %v", err)
	}
}
