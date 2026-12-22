package node

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
)

func (t *trials) prefix() string {
	digest := sha256.Sum256([]byte(t.dir))
	return fmt.Sprintf("vandra-trial-%x-", digest[:6])
}

func (t *trials) recordPath() string { return filepath.Join(filepath.Dir(t.dir), "trial-dir") }

func (t *trials) finish(dir string) {
	if err := os.RemoveAll(dir); err == nil {
		_ = os.Remove(t.recordPath())
	}
	if t.lease != nil {
		_ = t.lease.Close()
		t.lease = nil
	}
}
