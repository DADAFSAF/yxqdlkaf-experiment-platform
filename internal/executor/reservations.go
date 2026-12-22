package executor

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
	"sync"

	"github.com/DADAFSAF/yxqdlkaf-experiment-platform/internal/contract"
)

// StartPool bounds ordinary calls. Related pools share one lock so waiting
// for a group never consumes a partial allocation.
type StartPool struct {
	set            *poolSet
	name           string
	capacity, used int
}

type poolSet struct {
	mu      sync.Mutex
	changed chan struct{}
	pools   map[string]*StartPool
	groups  map[string]*heldGroup
}

type heldGroup struct {
	owner      contract.StartIdentity
	token      string
	pending    map[string]*StartPool
	leaderDone <-chan struct{}
}

// NewStartPools creates a process-local capacity domain keyed by executor ID.
func NewStartPools(limits map[string]int) (map[string]*StartPool, error) {
	set := &poolSet{changed: make(chan struct{}), groups: make(map[string]*heldGroup), pools: make(map[string]*StartPool)}
	for name, n := range limits {
		if n <= 0 {
			return nil, errors.New("executor start capacity must be positive")
		}
		set.pools[name] = &StartPool{set: set, name: name, capacity: n}
	}
	return maps.Clone(set.pools), nil
}

// NewStartPool creates one standalone pool for ordinary invocations.
func NewStartPool(capacity int) (*StartPool, error) {
	pools, err := NewStartPools(map[string]int{"": capacity})
	return pools[""], err
}

func (p *StartPool) acquire(ctx context.Context, call contract.StartCall) (string, error) {
	id := call.Identity()
	group := call.Intent.SlotGroup
	set := p.set
	if p.name != "" && id.Executor.ID != p.name {
		return "", errors.New("start pool binding mismatch")
	}
	if group == nil && call.Reservation != "" {
		return "", errors.New("unexpected reservation")
	}
	demand := map[*StartPool]int{p: 1}
	pending := map[string]*StartPool{}
	if group != nil {
		if id.RunID == "" || id.RequestID == "" || group.Stage == "" || group.Leader == "" || len(group.Members) < 2 || group.Members[id.StepKey] != id.Executor || !id.Executor.Valid() {
			return "", errors.New("invalid overlap group")
		}
		if err := call.Permit.Check(ctx, id); err != nil {
			return "", err
		}
		if group.Leader != id.StepKey {
			return "", p.redeem(ctx, call, id)
		}
		if call.Reservation != "" {
			return "", errors.New("unexpected leader reservation")
		}
		for step, executor := range group.Members {
			if step == id.StepKey {
				continue
			}
			target := set.pools[executor.ID]
			if step == "" || !executor.Valid() || target == nil {
				return "", errors.New("unknown reservation member or pool")
			}
			pending[step] = target
			demand[target]++
		}
		for target, n := range demand {
			if n > target.capacity {
				return "", fmt.Errorf("stage %s requires %d slots in %s, available %d", group.Stage, n, target.name, target.capacity)
			}
		}
	}
	for {
		set.mu.Lock()
		if err := waitingError(ctx, call.Permit); err != nil {
			set.mu.Unlock()
			return "", err
		}
		fits := true
		for target, n := range demand {
			if target.used+n > target.capacity {
				fits = false
				break
			}
		}
		if fits {
			token := ""
			if group != nil {
				if set.groups[id.RequestID] != nil {
					set.mu.Unlock()
					return "", errors.New("duplicate reservation owner")
				}
				token = rand.Text()
				set.groups[id.RequestID] = &heldGroup{owner: id, token: token, pending: pending}
			}
			for target, n := range demand {
				target.used += n
			}
			set.mu.Unlock()
			return token, nil
		}
		changed := set.changed
		set.mu.Unlock()
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-call.Permit.Done():
			return "", errors.New("launch withdrawn while waiting")
		case <-changed:
		}
	}
}

func waitingError(ctx context.Context, permit contract.StartPermit) error {
	select {
	case <-permit.Done():
		return errors.New("executor launch withdrawn")
	default:
		return ctx.Err()
	}
}

func (p *StartPool) redeem(ctx context.Context, call contract.StartCall, id contract.StartIdentity) error {
	set := p.set
	set.mu.Lock()
	defer set.mu.Unlock()
	if err := waitingError(ctx, call.Permit); err != nil {
		return err
	}
	for request, h := range set.groups {
		if h.token == call.Reservation && h.owner.RunID == id.RunID && h.owner.GroupHash == id.GroupHash && h.pending[id.StepKey] == p {
			// The reaper may not have acquired the lock yet.
			select {
			case <-h.leaderDone:
				set.releasePending(request, h)
				return errors.New("overlap leader already reaped")
			default:
			}
			delete(h.pending, id.StepKey)
			if len(h.pending) == 0 {
				delete(set.groups, request)
			}
			return nil
		}
	}
	return errors.New("reservation unavailable for this step")
}

// WithdrawReservation requires the original launch to be closed first. A
// concurrent waiter will observe the closed permit under the same pool lock.
func (p *StartPool) WithdrawReservation(original contract.StartCall, token string) error {
	if original.Permit == nil {
		return errors.New("missing owner permit")
	}
	select {
	case <-original.Permit.Done():
		return p.withdraw(original.Identity(), token)
	default:
		return errors.New("reservation owner is still authorized")
	}
}

func (p *StartPool) withdraw(id contract.StartIdentity, token string) error {
	set := p.set
	set.mu.Lock()
	defer set.mu.Unlock()
	h := set.groups[id.RequestID]
	if h == nil {
		return nil
	}
	if h.owner != id || p.name != id.Executor.ID || token != "" && h.token != token {
		return errors.New("reservation ownership mismatch")
	}
	set.releasePending(id.RequestID, h)
	return nil
}

// releasePending runs under the pool set lock. Redeemed members own their
// own slots until their respective local work completes.
func (s *poolSet) releasePending(request string, h *heldGroup) {
	for _, target := range h.pending {
		target.used--
	}
	delete(s.groups, request)
	s.signal()
}

// trackLocal links the reservation to the process before publishing its token.
// A late reaper must not release capacity belonging to a replacement group.
func (p *StartPool) trackLocal(id contract.StartIdentity, token string, done <-chan struct{}) {
	set := p.set
	if token != "" {
		set.mu.Lock()
		if h := set.groups[id.RequestID]; h != nil && h.token == token {
			h.leaderDone = done
		}
		set.mu.Unlock()
	}
	go func() {
		<-done
		set.mu.Lock()
		defer set.mu.Unlock()
		p.used--
		if h := set.groups[id.RequestID]; h != nil && token != "" && h.token == token {
			set.releasePending(id.RequestID, h)
		} else {
			set.signal()
		}
	}()
}

func (p *StartPool) release() {
	p.set.mu.Lock()
	defer p.set.mu.Unlock()
	p.used--
	p.set.signal()
}
func (s *poolSet) signal() { close(s.changed); s.changed = make(chan struct{}) }
