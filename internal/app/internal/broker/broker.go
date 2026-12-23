package broker

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const Slots = 32
const RouteBudget = 250 * time.Millisecond

var (
	ErrRefused     = errors.New("host refused plugin call")
	ErrBusy        = errors.New("plugin busy")
	ErrOpen        = errors.New("plugin circuit open")
	ErrInvalid     = errors.New("invalid plugin reply")
	ErrUnavailable = errors.New("plugin unavailable")
)

type Method string

const (
	Route    Method = "route"
	Approval Method = "approval/decide"
	Verify   Method = "verify"
	Notice   Method = "notice/judge"
	Tool     Method = "tool/call"
	Command  Method = "command/run"
	Card     Method = "card/action"
	Deliver  Method = "notify/deliver"
	Models   Method = "provider/models"
	Status   Method = "provider/status"
	Prepare  Method = "provider/prepare"
)

type limits struct {
	standard, maximum time.Duration
	hot               bool
}

var budgets = map[Method]limits{
	Route:    {RouteBudget, 3 * time.Second, true},
	Approval: {150 * time.Millisecond, 500 * time.Millisecond, true},
	Verify:   {3 * time.Second, 3 * time.Second, true},
	Notice:   {100 * time.Millisecond, 100 * time.Millisecond, true},
	Tool:     {30 * time.Second, 10 * time.Minute, false},
	Command:  {30 * time.Second, 10 * time.Minute, false},
	Card:     {10 * time.Second, 10 * time.Second, false},
	Deliver:  {10 * time.Second, 10 * time.Second, false},
	Models:   {10 * time.Second, 30 * time.Second, true},
	Status:   {10 * time.Second, 30 * time.Second, true},
	Prepare:  {2 * time.Second, 5 * time.Second, true},
}

type Instance struct {
	mu               sync.Mutex
	active, tools    atomic.Int32
	closedGeneration atomic.Uint64
	breaker          breaker
	windows          sync.Map
	fast             atomic.Uint64
}

type Invocation struct {
	wireTime *time.Duration
	Method   Method
	Start    time.Time
	Budget   time.Duration
}

type chainKey struct{}

type response[T any] struct {
	value   T
	err     error
	elapsed time.Duration
}

func Call[T any](parent context.Context, instance *Instance, invocation Invocation, run func(context.Context) (T, error)) (value T, err error) {
	limit, ok := budgets[invocation.Method]
	if !ok || invocation.Start.IsZero() || invocation.Start.After(time.Now()) || invocation.Budget < 0 {
		return value, ErrInvalid
	}
	chain, _ := parent.Value(chainKey{}).([]*Instance)
	if len(chain) >= 3 {
		return value, ErrInvalid
	}
	for _, called := range chain {
		if called == instance {
			return value, ErrInvalid
		}
	}
	budget := invocation.Budget
	if budget == 0 {
		budget = limit.standard
	}
	budget = min(budget, limit.maximum)
	ctx, cancel := context.WithDeadline(parent, invocation.Start.Add(budget))
	defer cancel()
	deadline, _ := ctx.Deadline()
	ctx = context.WithValue(ctx, chainKey{}, append(chain[:len(chain):len(chain)], instance))
	var elapsed time.Duration
	var ticket uint64
	defer func() { instance.finish(invocation, elapsed, deadline, err, ticket) }()
	if err = ctx.Err(); err != nil {
		return value, err
	}
	ticket, err = instance.enter(invocation.Method, limit.hot)
	if err != nil {
		return value, err
	}
	answer := make(chan response[T], 1)
	go func() {
		started := time.Now()
		result := response[T]{err: ctx.Err()}
		if result.err == nil {
			result.value, result.err = invoke(ctx, run)
		}
		result.elapsed = time.Since(started)
		if invocation.wireTime != nil {
			result.elapsed = *invocation.wireTime
		}
		instance.leave(invocation.Method)
		answer <- result
	}()
	select {
	case result := <-answer:
		elapsed = result.elapsed
		if err = ctx.Err(); err != nil {
			return value, err
		}
		if !time.Now().Before(deadline) {
			return value, context.DeadlineExceeded
		}
		return result.value, result.err
	case <-ctx.Done():
		return value, ctx.Err()
	}
}

func invoke[T any](ctx context.Context, run func(context.Context) (T, error)) (value T, err error) {
	defer func() {
		if recover() != nil {
			err = ErrUnavailable
		}
	}()
	return run(ctx)
}

func (instance *Instance) enter(method Method, hot bool) (uint64, error) {
	if instance.active.Add(1) > Slots {
		instance.active.Add(-1)
		return 0, ErrBusy
	}
	if method == Tool && instance.tools.Add(1) > 8 {
		instance.leave(method)
		return 0, ErrBusy
	}
	if !hot {
		return 0, nil
	}
	if generation := instance.closedGeneration.Load(); generation != ^uint64(0) {
		return generation + 1, nil
	}
	instance.mu.Lock()
	ticket := instance.breaker.admit(time.Now())
	instance.mu.Unlock()
	if ticket == 0 {
		instance.leave(method)
		return 0, ErrOpen
	}
	return ticket, nil
}

func (instance *Instance) leave(method Method) {
	instance.active.Add(-1)
	if method == Tool {
		instance.tools.Add(-1)
	}
}

func (instance *Instance) Reset() {
	instance.mu.Lock()
	defer instance.mu.Unlock()
	instance.breaker = breaker{generation: instance.breaker.generation + 1}
	instance.fast.Store(0)
	instance.closedGeneration.Store(instance.breaker.generation)
}

func Decide(ctx context.Context, instance *Instance, invocation Invocation, confirmed func() bool, run func(context.Context) (string, error)) string {
	if invocation.Method != Approval {
		return "ask"
	}
	decision, err := Call(ctx, instance, invocation, func(ctx context.Context) (string, error) {
		decision, err := run(ctx)
		if err != nil {
			return "", err
		}
		switch decision {
		case "allow":
			if !confirmed() {
				return "abstain", nil
			}
			return decision, nil
		case "deny", "ask", "abstain":
			return decision, nil
		default:
			return "", ErrInvalid
		}
	})
	if err != nil {
		return "ask"
	}
	return decision
}
