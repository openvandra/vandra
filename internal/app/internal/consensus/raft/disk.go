package raft

import (
	etcdraft "go.etcd.io/raft/v3"

	"github.com/Bowl42/vandra/internal/app/internal/consensus"
)

// Disk is what the plugin keeps in its directory: the log, the hard state
// and the configuration it started. It survives a restart of the plugin;
// the prototype holds it in memory, the shipped plugin in a write-ahead
// log synced before an entry is acknowledged.
type Disk struct {
	storage *etcdraft.MemoryStorage
	epoch   consensus.Epoch
	roles   map[uint64]consensus.Role
}

// NewDisk returns an empty directory.
func NewDisk() *Disk { return &Disk{} }

func (d *Disk) empty() bool { return d.storage == nil }
