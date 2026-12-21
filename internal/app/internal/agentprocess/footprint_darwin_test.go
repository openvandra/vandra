package agentprocess

import (
	"os"
	"testing"
)

func TestDarwinFootprint(t *testing.T) {
	if bytes, ok := footprint(os.Getpid()); !ok || bytes == 0 {
		t.Fatalf("current process footprint = %d, available = %v", bytes, ok)
	}
	if _, ok := footprint(-1); ok {
		t.Fatal("reported a footprint for an invalid PID")
	}
}
