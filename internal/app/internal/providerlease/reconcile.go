package providerlease

import (
	"errors"
	"os"
	"path/filepath"
)

type Recovery struct {
	Live     []*Lease
	Finished []Record
}

func (issuer *Issuer) Reconcile(records []Record, reattach func(Record) bool) (Recovery, error) {
	issuer.startup.Lock()
	defer issuer.startup.Unlock()
	if issuer.ready.Load() {
		return Recovery{}, ErrNotDispatched
	}
	if len(records) > 64 {
		return Recovery{}, ErrCapacity
	}
	var result Recovery
	keep := make(map[string]bool)
	for _, record := range records {
		if issuer.valid(record.Binding) && record.Generation > 0 && record.State == Open && record.Dispatched && record.Path == issuer.path(record.Binding) && reattach != nil && reattach(record) {
			lease, err := issuer.restore(record)
			if err == nil {
				result.Live = append(result.Live, lease)
				keep[record.Path] = true
				continue
			}
		}
		if record.State == Closed || !record.Dispatched {
			record.State = NotDispatched
		} else {
			record.State = Ended
		}
		record.Generation++
		result.Finished = append(result.Finished, record)
	}
	stopped := map[string]bool{}
	for _, record := range result.Finished {
		if record.Path != "" && keep[record.Path] {
			continue
		}
		issuer.hooks.Stop(record)
		stopped[record.Path] = true
	}
	files, err := os.ReadDir(issuer.dir)
	for _, file := range files {
		path := filepath.Join(issuer.dir, file.Name())
		if !keep[path] {
			if !stopped[path] {
				issuer.hooks.Stop(Record{Path: path, Binding: Binding{Delivery: File}})
			}
			err = errors.Join(err, remove(path))
		}
	}
	if err != nil {
		for _, lease := range result.Live {
			err = errors.Join(err, lease.Withdraw())
		}
		return Recovery{}, err
	}
	issuer.ready.Store(true)
	return result, nil
}

func (issuer *Issuer) restore(record Record) (*Lease, error) {
	lease, err := issuer.register(record.Binding)
	if err != nil {
		return nil, err
	}
	lease.guard.Lock()
	defer lease.guard.Unlock()
	if !lease.guard.active[lease] {
		return nil, ErrNotDispatched
	}
	lease.record = record
	if _, err = lease.attach(); err != nil {
		lease.record.State = Closed
		return nil, errors.Join(err, lease.finish(false))
	}
	return lease, nil
}
