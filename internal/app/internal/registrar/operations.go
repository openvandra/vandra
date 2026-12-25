package registrar

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"math"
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

func (m *Machine) execute(entry ledgerEntry, p Proposal) Result {
	command := p.Command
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
		// Not recorded, so the same op can be asked again once confirmed.
		if m.Recovering() {
			return Result{Code: CodeReserved}
		}
		entry.Result.Status = Pending
		entry.Result.Call = command.Call
	}
	if !m.room(entry) {
		return Result{Code: CodeLedgerFull}
	}
	if command.Kind != KindDispatch {
		entry.Result = m.preflight(entry.Index, p)
	}
	if command.Kind == KindRestrict && (entry.Result.Code == CodeFull || entry.Result.Code == CodeStaleGen) {
		return entry.Result
	}
	m.ledger.add(entry, &m.dirty)
	return entry.Result
}

func (m *Machine) room(entry ledgerEntry) bool {
	ledger := &m.ledger
	cutoff := ledger.unknownCutoff(entry.At)
	if ledger.oldestUnknown < cutoff && ledger.reserved != 0 {
		ledger.oldestUnknown = math.MaxInt64
		globalCutoff := ledger.clock - 7*ledgerAge
		for index := len(ledger.order) - 1; index >= 0; index-- {
			old := ledger.entries[ledger.order[index]]
			if old.Result.Status != Unknown {
				continue
			}
			// Only the proposing principal can expire its own calls ahead of the stepped clock.
			if old.At < globalCutoff || old.Principal == entry.Principal && old.At < cutoff {
				ledger.evict(index, &m.dirty)
			} else {
				ledger.oldestUnknown = min(ledger.oldestUnknown, old.At)
			}
		}
	}
	return ledger.held[entry.Principal] < 64 && ledger.reserved+entry.size()+128 <= ledgerBytes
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
	m.dirty.meta = true
	for _, key := range m.ledger.order {
		entry := m.ledger.entries[key]
		if entry.Result.Status == Pending {
			m.ledger.account(entry, -1)
			entry.Result.Status = Unknown
			entry.At = max(entry.At, m.ledger.clock)
			m.ledger.account(entry, 1)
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
	var last uint64
	for _, key := range ledger.order {
		entry := ledger.entries[key]
		if entry.Index <= last || entry.Index > m.Applied || key.principal == "" || key.op == "" || len(key.principal) > MaxOp || len(key.op) > MaxOp || len(entry.Key) > maxTarget || len(entry.Result.Data) > base64.StdEncoding.EncodedLen(1024) {
			return ErrInvalid
		}
		last = entry.Index
		if entry.Kind == KindDispatch {
			if entry.Method == "" || entry.Generation == "" || entry.Result.Call == "" || entry.Result.Revision.Index == 0 || entry.Result.Revision.Index > entry.Index {
				return ErrInvalid
			}
			switch entry.Result.Status {
			case Pending, Unknown:
				if entry.Result.Data != "" {
					return ErrInvalid
				}
			case Done, Failed:
				if data, err := base64.StdEncoding.DecodeString(entry.Result.Data); err != nil || len(data) > 1024 {
					return ErrInvalid
				}
			default:
				return ErrInvalid
			}
		} else if entry.Result.Status != "" {
			return ErrInvalid
		}
		if len(entry.Method) > MaxOp || len(entry.Generation) > MaxOp || len(entry.Result.Call) > MaxOp || len(entry.Actor) > MaxOp {
			return ErrInvalid
		}
		if ledger.held[key.principal] > 64 || ledger.perPrinc[key.principal] > ledgerPerPrincipal {
			return ErrLedgerFull
		}
	}
	return nil
}
