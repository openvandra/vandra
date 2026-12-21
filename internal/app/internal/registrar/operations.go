package registrar

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
)

const (
	Pending           = "pending"
	Unknown           = "unknown"
	Done              = "done"
	Failed            = "failed"
	KindDispatch Kind = "dispatch"
	KindComplete Kind = "complete"
	KindAck      Kind = "ack"
)

var ErrLedgerFull = errors.New("registrar: operation ledger full")

type operationKey struct{}

func WithOperation(ctx context.Context, principal, op, method string, payload []byte) context.Context {
	digest := sha256.Sum256(payload)
	return context.WithValue(ctx, operationKey{}, Proposal{Principal: principal, Op: op, Command: Command{Method: method, Request: hex.EncodeToString(digest[:])}})
}

func ForCaller(ctx context.Context, proposal Proposal) Proposal {
	if request, ok := ctx.Value(operationKey{}).(Proposal); ok {
		proposal.Principal, proposal.Op = request.Principal, request.Op
		proposal.Command.Method, proposal.Command.Request = request.Command.Method, request.Command.Request
	}
	return proposal
}

func (m *Machine) execute(entry ledgerEntry, command Command) Result {
	if command.Kind == KindComplete || command.Kind == KindAck {
		return m.settle(entry, command)
	}
	if len(entry.Kind) > MaxOp || len(command.Generation) > MaxOp || len(command.Method) > MaxOp {
		return Result{Code: CodeInvalid}
	}
	entry.Generation = command.Generation
	entry.Method = command.Method
	revision := Revision{Epoch: m.Epoch, Index: entry.Index}
	entry.Result = Result{Code: CodeOK, Revision: revision}
	if command.Kind == KindDispatch {
		if command.Key == "" || len(command.Key) > maxTarget || command.Call == "" || len(command.Call) > MaxOp || command.Method == "" || command.Generation == "" || len(command.Value) > MaxEntry {
			return Result{Code: CodeInvalid}
		}
		entry.Result.Status = Pending
		entry.Result.Call = command.Call
		entry.Term = m.term
	}
	if !m.room(entry) {
		return Result{Code: CodeLedgerFull}
	}
	if command.Kind != KindDispatch {
		entry.Result = m.run(revision, command)
	}
	m.ledger.add(entry, &m.dirty)
	return entry.Result
}

func (m *Machine) room(entry ledgerEntry) bool {
	count, held, bytes := 0, 0, 0
	for index := len(m.ledger.order) - 1; index >= 0; index-- {
		key := m.ledger.order[index]
		old := m.ledger.entries[key]
		if !old.protected() {
			continue
		}
		if _, live := m.ledger.get(key.principal, key.op, m.ledger.clock); !live {
			m.ledger.evict(index, &m.dirty)
			continue
		}
		if old.Principal == entry.Principal {
			count++
		}
		held++
		bytes += old.size()
	}
	return count < 64 && held < ledgerEntries && bytes+entry.size()+128 <= ledgerBytes
}

func (m *Machine) settle(receipt ledgerEntry, command Command) Result {
	entry, ok := m.ledger.get(receipt.Principal, command.Key, receipt.At)
	if !ok || entry.Result.Revision != command.IfRevision || entry.Generation != command.Generation {
		return Result{Code: CodeConflict}
	}
	if command.Kind == KindAck {
		if len(command.Actor) > MaxOp {
			return Result{Code: CodeInvalid}
		}
		entry.Actor = command.Actor
		if entry.Result.Status != Unknown {
			return Result{Code: CodeConflict}
		}
		entry.Result.Status = Failed
		entry.Result.Code = "acknowledged"
	} else {
		if entry.Result.Status != Pending || entry.Result.Call != command.Call {
			return Result{Code: CodeConflict}
		}
		switch command.Outcome {
		case Done, Failed, Unknown:
			entry.Result.Status = command.Outcome
		default:
			return Result{Code: CodeInvalid}
		}
		if len(command.Value) <= 1024 && command.Outcome != Unknown {
			entry.Result.Data = base64.StdEncoding.EncodeToString(command.Value)
		}
	}
	entry.Index, entry.At = receipt.Index, receipt.At
	m.ledger.add(entry, &m.dirty)
	return Result{Code: CodeOK, Revision: entry.Result.Revision}
}

func (m *Machine) Reconcile(term uint64) {
	if term != 0 && term == m.term {
		return
	}
	m.term = term
	for _, key := range m.ledger.order {
		entry := m.ledger.entries[key]
		if entry.Result.Status == Pending && (term == 0 || entry.Term != term) {
			entry.Result.Status = Unknown
			entry.At = max(entry.At, m.ledger.clock)
			m.ledger.entries[key] = entry
			m.dirty.ledger[bucketOf(key.principal+"\x00"+key.op)] = true
		}
	}
}

type Operation struct {
	Method, Generation, Target string
	Result                     Result
}

func (m *Machine) Evictions() uint64 { return m.ledger.evictions }

func (m *Machine) Lookup(principal, op string, at int64) (Operation, bool, error) {
	entry, ok := m.ledger.get(principal, op, at)
	if !ok {
		return Operation{}, false, nil
	}
	result := entry.Result
	if result.Status == "" {
		result.Status = Done
		if result.Code != CodeOK {
			result.Status = Failed
		}
	}
	return Operation{Method: entry.Method, Generation: entry.Generation, Target: entry.Key, Result: result}, true, nil
}

func (l *Local) Lookup(ctx context.Context, principal, op string, at int64) (Operation, bool, error) {
	if err := ctx.Err(); err != nil {
		return Operation{}, false, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.m.Lookup(principal, op, at)
}

func (m *Machine) validateLedger() error {
	ledger := &m.ledger
	if len(ledger.entries) != len(ledger.order) || len(ledger.entries) > ledgerEntries || ledger.bytes > ledgerBytes {
		return ErrLedgerFull
	}
	held := map[string]int{}
	var last uint64
	for _, key := range ledger.order {
		entry := ledger.entries[key]
		if entry.Index <= last || entry.Index > m.Applied || key.principal == "" || key.op == "" || len(key.principal) > MaxOp || len(key.op) > MaxOp || len(entry.Key) > maxTarget || len(entry.Result.Data) > base64.StdEncoding.EncodedLen(1024) {
			return ErrInvalid
		}
		last = entry.Index
		if entry.protected() {
			held[key.principal]++
		}
		if held[key.principal] > 64 || ledger.perPrinc[key.principal] > ledgerPerPrincipal {
			return ErrLedgerFull
		}
	}
	return nil
}
