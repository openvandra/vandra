//go:build !windows

package node

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTrialRecovery(t *testing.T) {
	base := shortDir(t)
	t.Setenv("TMPDIR", base)
	dir := filepath.Join(base, strings.Repeat("d", 80))
	start := func() *trials { return newTrials(dir, nil, slog.New(slog.DiscardHandler)) }
	trial := start()
	path, err := trial.prepare()
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(trial.recordPath()); err != nil || string(data) != path {
		t.Fatalf("missing recovery record: %q %v", data, err)
	}
	other, err := os.MkdirTemp(base, "vandra-trial-other-")
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, trial.prefix()+"link")
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	start()
	if _, err := os.Stat(path); err != nil {
		t.Fatal("active trial removed", err)
	}
	if err := trial.lease.Close(); err != nil {
		t.Fatal(err)
	}
	start()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("recorded directory remains", err)
	}
	orphan, err := os.MkdirTemp(base, trial.prefix())
	if err != nil {
		t.Fatal(err)
	}
	start()
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("unrecorded directory remains", err)
	}
	for _, kept := range []string{other, link} {
		if _, err := os.Lstat(kept); err != nil {
			t.Fatal(err)
		}
	}
}
