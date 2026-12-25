package providerlease

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/openvandra/vandra/internal/app/internal/providersecret"
)

type events struct{ stops, interrupts, checks atomic.Int32 }

func fixture(t *testing.T) (*Issuer, Binding, *events) {
	t.Helper()
	events := new(events)
	value := []byte("synthetic-value")
	meta, _ := providersecret.Change(providersecret.Metadata{}, providersecret.Replace, value)
	binding := Binding{"node", "grant", "turn", "attempt", "endpoint", strings.Repeat("a", 26), meta, File}
	issuer, err := New(t.TempDir(), binding.Node, Hooks{
		Check: func(Binding) error { events.checks.Add(1); return nil },
		Read:  func(Binding) ([]byte, error) { return value, nil },
		Stop:  func(Record) { events.stops.Add(1) },
		Interrupt: func(_ Record, err error) {
			if errors.Is(err, ErrWithdrawn) {
				events.interrupts.Add(1)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = issuer.Issue(binding); err == nil {
		t.Fatal("early issue")
	}
	if _, err = issuer.Reconcile(nil, nil); err != nil {
		t.Fatal(err)
	}
	return issuer, binding, events
}

func issue(t *testing.T, issuer *Issuer, binding Binding) *Lease {
	t.Helper()
	lease, err := issuer.Issue(binding)
	if err != nil {
		t.Fatal(err)
	}
	if err = lease.Dispatch(lease.Record().Generation); err != nil {
		t.Fatal(err)
	}
	return lease
}

func openLease(t *testing.T, issuer *Issuer, binding Binding) *Lease {
	t.Helper()
	lease := issue(t, issuer, binding)
	err := lease.Open(lease.Record().Generation, func(record Record, value []byte) error {
		if record.Delivery == Env {
			if record.Path != "" || !binding.Credential.Matches(value) {
				t.Fatal("environment delivery")
			}
		} else {
			info, err := os.Stat(record.Path)
			if err != nil || info.Mode().Perm() != 0600 || value != nil {
				t.Fatal("file delivery", err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return lease
}

func TestRetryLastReferenceCleanup(t *testing.T) {
	for _, mode := range []string{"original", "current", "replacement"} {
		t.Run(mode, func(t *testing.T) {
			issuer, binding, events := fixture(t)
			lease := openLease(t, issuer, binding)
			record := lease.Record()
			// Make lookup fail even when the test runs as root.
			saved := issuer.dir + "-saved"
			if err := os.Rename(issuer.dir, saved); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(issuer.dir, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := lease.End(record.Generation); err == nil {
				t.Fatal("expected cleanup failure")
			}
			if err := os.Remove(issuer.dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(saved, issuer.dir); err != nil {
				t.Fatal(err)
			}
			var next *Lease
			if mode == "replacement" {
				binding.Attempt = "replacement"
				next = openLease(t, issuer, binding)
			}
			generation := record.Generation
			if mode == "current" {
				generation = lease.Record().Generation
			}
			if err := lease.End(generation); err != nil {
				t.Fatal(err)
			}
			if lease.Record().Generation != record.Generation+1 || events.stops.Load() != 0 {
				t.Fatal("repeated end effects")
			}
			if next != nil {
				if _, err := os.Stat(record.Path); err != nil {
					t.Fatal(err)
				}
				if err := next.End(next.Record().Generation); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := os.Stat(record.Path); !os.IsNotExist(err) || issuer.count.Load() != 0 {
				t.Fatal("cleanup incomplete", err)
			}
		})
	}
}

func TestLender(t *testing.T) {
	issuer, binding, events := fixture(t)
	first := openLease(t, issuer, binding)
	binding.Attempt = "second"
	second := openLease(t, issuer, binding)
	previous := first.Record()
	if previous.Tag != second.Record().Tag || first.End(previous.Generation) != nil {
		t.Fatal("sharing")
	}
	if _, err := os.Stat(previous.Path); err != nil {
		t.Fatal(err)
	}
	if second.End(second.Record().Generation) != nil || events.stops.Load() != 0 {
		t.Fatal("resting")
	}
	if _, err := os.Stat(previous.Path); !os.IsNotExist(err) {
		t.Fatal("file retained")
	}
	binding.Attempt = "third"
	third := openLease(t, issuer, binding)
	if previous.Tag == third.Record().Tag || !errors.Is(first.End(previous.Generation), ErrNotDispatched) {
		t.Fatal("late completion")
	}
	if _, err := os.Stat(previous.Path); err != nil {
		t.Fatal(err)
	}
	binding.Credential, _ = providersecret.Change(binding.Credential, providersecret.Rotate, []byte("synthetic-value"))
	binding.Attempt = "fourth"
	fourth := openLease(t, issuer, binding)
	if events.stops.Load() != 0 || fourth.Record().Path == previous.Path {
		t.Fatal("rotation")
	}
	if err := issuer.WithdrawKeyID(binding.Entry, previous.Credential.KeyID); err != nil || third.Record().State != Withdrawn || fourth.Record().State != Open || events.interrupts.Load() != 1 || events.stops.Load() != 1 {
		t.Fatal("targeted revoke", err)
	}
	if fourth.End(fourth.Record().Generation) != nil || issuer.WithdrawInstance(binding.Instance) != nil || events.stops.Load() != 2 {
		t.Fatal("resting revoke")
	}
}

func TestGuard(t *testing.T) {
	for _, delivery := range []Delivery{File, Env} {
		issuer, binding, events := fixture(t)
		binding.Delivery = delivery
		lease := issue(t, issuer, binding)
		generation := lease.Record().Generation
		never := func(Record, []byte) error { t.Error("unexpected dispatch"); return nil }
		if lease.Open(generation+1, never) != ErrNotDispatched || lease.Withdraw() != nil || lease.Open(generation, never) != ErrNotDispatched || lease.Record().State != NotDispatched {
			t.Fatal("stale opener")
		}
		lease = issue(t, issuer, binding)
		started := make(chan struct{})
		done := make(chan error, 1)
		err := lease.Open(generation, func(Record, []byte) error {
			go func() { close(started); done <- issuer.WithdrawEntry(binding.Entry) }()
			<-started
			if events.stops.Load() != 0 {
				t.Error("stop during send")
			}
			return nil
		})
		if err != nil || <-done != nil || events.interrupts.Load() != 1 || events.stops.Load() != 1 {
			t.Fatal("withdraw", err)
		}
		if delivery == Env {
			lease = openLease(t, issuer, binding)
			if lease.End(lease.Record().Generation) != nil || events.stops.Load() != 2 {
				t.Fatal("environment kept")
			}
		}
	}
}

func TestCapacity(t *testing.T) {
	issuer, binding, _ := fixture(t)
	var lease *Lease
	for index := range 64 {
		binding.Holder = fmt.Sprint(index)
		lease = issue(t, issuer, binding)
	}
	binding.Holder = "other"
	if _, err := issuer.Issue(binding); err != ErrCapacity {
		t.Fatal(err)
	}
	if err := lease.Withdraw(); err != nil {
		t.Fatal(err)
	}
	issue(t, issuer, binding)
}

func TestRestart(t *testing.T) {
	issuer, binding, events := fixture(t)
	old := openLease(t, issuer, binding)
	record := old.Record()
	binding.Holder = "other"
	orphan := issue(t, issuer, binding).Record()
	if err := os.WriteFile(orphan.Path, []byte("stale"), 0600); err != nil {
		t.Fatal(err)
	}
	next, err := New(filepath.Dir(issuer.dir), binding.Node, issuer.hooks)
	if err != nil {
		t.Fatal(err)
	}
	result, err := next.Reconcile([]Record{record, orphan}, func(Record) bool { return true })
	if err != nil || len(result.Live) != 1 || len(result.Finished) != 1 || result.Finished[0].State != NotDispatched || events.checks.Load() != 3 || events.stops.Load() != 1 {
		t.Fatal(result, err)
	}
	restored := result.Live[0].Record()
	if restored.Generation != record.Generation || restored.Tag == record.Tag {
		t.Fatal("reattach")
	}
	if err = old.End(record.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(orphan.Path); !os.IsNotExist(err) {
		t.Fatal("orphan file")
	}
	if _, err = os.Stat(record.Path); err != nil {
		t.Fatal(err)
	}
}

func TestPolicyDenied(t *testing.T) {
	issuer, binding, _ := fixture(t)
	record := openLease(t, issuer, binding).Record()
	hooks := issuer.hooks
	denied := errors.New("restricted")
	hooks.Check = func(Binding) error { return denied }
	next, err := New(filepath.Dir(issuer.dir), binding.Node, hooks)
	if err != nil {
		t.Fatal(err)
	}
	result, err := next.Reconcile([]Record{record}, func(Record) bool { return true })
	if err != nil || len(result.Live) != 0 || len(result.Finished) != 1 {
		t.Fatal(result, err)
	}
	if _, err = os.Stat(record.Path); !os.IsNotExist(err) {
		t.Fatal("restricted file kept")
	}
	if _, err = next.Issue(binding); err != denied {
		t.Fatal(err)
	}
}
