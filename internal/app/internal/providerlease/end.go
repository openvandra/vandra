package providerlease

import "errors"

func (lease *Lease) End(generation uint64) error {
	lease.guard.Lock()
	defer lease.guard.Unlock()
	retry := lease.cleanupPending && generation == lease.record.Generation-1
	if generation != lease.record.Generation && !retry {
		return ErrNotDispatched
	}
	return lease.finish(false)
}

func (lease *Lease) Withdraw() error {
	lease.guard.Lock()
	defer lease.guard.Unlock()
	return lease.finish(true)
}

func (lease *Lease) finish(withdraw bool) error {
	group := lease.guard
	issuer := lease.issuer
	record := &lease.record
	if !group.active[lease] {
		if lease.cleanupPending {
			defer issuer.cleanup(scope{record.Holder, record.Entry}, group)
			return lease.cleanupFile()
		}
		return nil
	}
	delete(group.active, lease)
	defer issuer.count.Add(-1)
	defer issuer.cleanup(scope{record.Holder, record.Entry}, group)
	record.Generation++
	if record.State == Closed {
		record.State = NotDispatched
		return nil
	}
	record.State = Ended
	if withdraw {
		record.State = Withdrawn
		issuer.hooks.Interrupt(*record, ErrWithdrawn)
	}
	if record.Delivery == Env {
		issuer.hooks.Stop(*record)
		return nil
	}
	key := record.Credential.KeyID
	shared := group.files[key]
	if shared == nil || shared.record.Tag != record.Tag {
		return nil
	}
	shared.refs--
	if withdraw {
		shared.retired = true
	}
	if shared.refs > 0 {
		return nil
	}
	issuer.mu.Lock()
	if len(issuer.groups) > 64 {
		shared.retired = true
	}
	issuer.mu.Unlock()
	if shared.retired {
		issuer.hooks.Stop(*record)
	}
	return lease.cleanupFile()
}

// A retry may follow a fresh attachment at the same path. Only retry unlink,
// never the generation, reference count or process transitions.
func (lease *Lease) cleanupFile() error {
	group := lease.guard
	key := lease.record.Credential.KeyID
	shared := group.files[key]
	if shared == nil || shared.refs != 0 || shared.record.Tag != lease.record.Tag {
		lease.cleanupPending = false
		return nil
	}
	err := shared.remove()
	lease.cleanupPending = err != nil
	if shared.retired && err == nil {
		delete(group.files, key)
	}
	return err
}

func (issuer *Issuer) WithdrawEntry(entry string) error {
	return issuer.withdraw(entry, func(record Record) bool { return record.Entry == entry })
}

func (issuer *Issuer) WithdrawKeyID(entry, key string) error {
	return issuer.withdraw(entry, func(record Record) bool { return record.Entry == entry && record.Credential.KeyID == key })
}

func (issuer *Issuer) WithdrawInstance(instance string) error {
	return issuer.withdraw("", func(record Record) bool { return record.Instance == instance })
}

func (issuer *Issuer) withdraw(entry string, matches func(Record) bool) error {
	issuer.startup.Lock()
	defer issuer.startup.Unlock()
	issuer.mu.Lock()
	groups := make(map[scope]*guard, len(issuer.groups))
	for key, group := range issuer.groups {
		if entry != "" && key.entry != entry {
			continue
		}
		groups[key] = group
	}
	issuer.mu.Unlock()
	var result error
	for key, group := range groups {
		group.Lock()
		for lease := range group.active {
			if matches(lease.record) {
				result = errors.Join(result, lease.finish(true))
			}
		}
		for id, shared := range group.files {
			if matches(shared.record) && shared.refs == 0 {
				issuer.hooks.Stop(shared.record)
				err := shared.remove()
				result = errors.Join(result, err)
				if err == nil {
					delete(group.files, id)
				}
			}
		}
		issuer.cleanup(key, group)
		group.Unlock()
	}
	return result
}
