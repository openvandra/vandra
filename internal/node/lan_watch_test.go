package node

import (
	"net/netip"
	"sync/atomic"
	"testing"
	"time"
)

func TestLANWatchRescansAndStopsWithServing(t *testing.T) {
	m, n := testLANManager(t, t.TempDir(), nil)
	var scans, changes atomic.Int32
	scanned := make(chan struct{}, 1)
	m.addresses = func() ([]netip.Addr, error) {
		scans.Add(1)
		select {
		case scanned <- struct{}{}:
		default:
		}
		return n.source()
	}
	m.networkChanged = func() { changes.Add(1) }
	m.pollInterval, m.fallbackInterval = 10*time.Millisecond, 10*time.Millisecond
	wait := func(want int32) {
		t.Helper()
		deadline := time.NewTimer(5 * time.Second)
		defer deadline.Stop()
		for changes.Load() == 0 || scans.Load() < want {
			select {
			case <-scanned:
			case <-deadline.C:
				t.Fatal("network watcher did not rescan LAN")
			}
		}
	}
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	wait(2)
	if scans.Load() < 2 {
		t.Fatal("network change did not rescan listeners")
	}
	done := m.done
	if _, err := m.SetLAN(false); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("watcher did not stop with LAN off")
	}
	before := scans.Load()
	time.Sleep(30 * time.Millisecond)
	if scans.Load() != before {
		t.Fatal("rescanned with LAN off")
	}
	changes.Store(0)
	if _, err := m.SetLAN(true); err != nil {
		t.Fatal(err)
	}
	wait(before + 2)
	m.Close()
	select {
	case <-m.done:
	default:
		t.Fatal("Close left network watcher running")
	}
}
