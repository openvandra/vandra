package group

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// A Node that formed a group alone and then joined another Network holds
// no group of that Network: it is neither a member nor fresh.
func TestAGroupOfAnotherNetworkIsNone(t *testing.T) {
	n := newNet(t, nodeA)
	n.form(voter(nodeA))
	n.leader()
	n.crash(nodeA)
	cfg := n.cfgs[nodeA]
	cfg.Network = "another"
	node, err := New(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := node.Start(); !errors.Is(err, ErrNotMember) {
		t.Fatalf("started the other Network's group: %v", err)
	}
	if node.Member() || node.Fresh() {
		t.Fatalf("member %v, fresh %v in a group of another Network", node.Member(), node.Fresh())
	}
}

// everyFileCounts fails for a file a group wrote to dir that Artifact, on
// finding it alone, would not take for a group's.
func everyFileCounts(t *testing.T, dir string) {
	t.Helper()
	files := 0
	if err := filepath.WalkDir(dir, func(path string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return err
		}
		files++
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		only := t.TempDir()
		if err := os.MkdirAll(filepath.Dir(filepath.Join(only, rel)), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(only, rel), nil, 0o600); err != nil {
			return err
		}
		if found, err := Artifact(only); err != nil || found == "" {
			t.Errorf("%s is not taken for a group's: %v", rel, err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if files == 0 {
		t.Error("the group wrote nothing")
	}
}

// What a group writes as it is formed, joined and written to is each
// enough to say there is one; TestRecoveryRestartsBeforeElection asks the
// same of a recovery.
func TestEveryFileOfAGroupSaysThereIsOne(t *testing.T) {
	n := newNet(t, nodeA)
	if _, err := n.nodes[nodeA].FormRaftID(); err != nil {
		t.Fatal(err)
	}
	everyFileCounts(t, n.cfgs[nodeA].Dir)

	n = threeMembers(t, true)
	n.mustPut(n.ready().cfg.Self, "k", "v")
	for _, cfg := range n.cfgs {
		everyFileCounts(t, cfg.Dir)
	}
}
