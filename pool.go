package hatch

import (
	"context"
	"errors"
	"sync"
	"time"
)

// ErrBusy means local capacity was exhausted before contacting the device.
var ErrBusy = errors.New("hatch: detail capacity exhausted")

// PoolOptions applies to one camera. Zero values select 20s idle and 60s
// cooldown. A nil DetailRunner disables the optional second slot.
type PoolOptions struct {
	IdleTimeout, RetryAfter time.Duration
}

// DetailRunner owns one connection from open through cleanup. Publish exactly
// once after validating the first frame. Stop on cancellation and return only
// after closing the transport. Handles must support concurrent snapshot reads.
type DetailRunner[T any] func(ctx context.Context, publish func(T)) error

type detailRun[T any] struct {
	ctx         context.Context
	cancel      context.CancelFunc
	ready, done chan struct{}
	value       T
	published   bool
	readers     int
	until       time.Time
	timer       *time.Timer
}

// StreamPool shares a caller-owned permanent feed and at most one optional
// detail feed across consumers. A pool is scoped to one authorized source.
type StreamPool[T any] struct {
	mu     sync.Mutex
	ctx    context.Context
	cancel context.CancelFunc
	base   T
	run    DetailRunner[T]
	opts   PoolOptions
	active *detailRun[T]
	retry  time.Time
}

// Keep handles, potentially including local transport data, out of diagnostics.
func (*StreamPool[T]) String() string     { return "Hatch StreamPool" }
func (p *StreamPool[T]) GoString() string { return p.String() }

func NewStreamPool[T any](parent context.Context, base T, opts PoolOptions, run DetailRunner[T]) *StreamPool[T] {
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = 20 * time.Second
	}
	if opts.RetryAfter <= 0 {
		opts.RetryAfter = time.Minute
	}
	ctx, cancel := context.WithCancel(parent)
	return &StreamPool[T]{ctx: ctx, cancel: cancel, base: base, run: run, opts: opts}
}

// Current returns an immediately usable snapshot handle and whether it is
// the detail feed. Polling alone never opens or prolongs a connection.
func (p *StreamPool[T]) Current() (T, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if a := p.active; a != nil && a.published && a.ctx.Err() == nil {
		return a.value, true
	}
	return p.base, false
}

// Warm is a nonblocking demand signal, safe on the motion detection path.
func (p *StreamPool[T]) Warm() { p.demand() }

func (p *StreamPool[T]) demand() *detailRun[T] {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	if p.ctx.Err() != nil || p.run == nil || now.Before(p.retry) {
		return nil
	}
	a := p.active
	if a == nil {
		ctx, cancel := context.WithCancel(p.ctx)
		a = &detailRun[T]{ctx: ctx, cancel: cancel, ready: make(chan struct{}), done: make(chan struct{})}
		p.active = a
		go p.serve(a)
	} else if a.ctx.Err() != nil {
		return nil
	}
	p.touch(a, now)
	return a
}

func (p *StreamPool[T]) touch(a *detailRun[T], now time.Time) {
	a.until = now.Add(p.opts.IdleTimeout)
	if a.timer == nil && a.readers == 0 {
		a.timer = time.AfterFunc(p.opts.IdleTimeout, func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if p.active != a || a.ctx.Err() != nil {
				return
			}
			if a.readers > 0 {
				a.timer = nil
				return
			}
			if left := time.Until(a.until); left > 0 {
				a.timer.Reset(left)
				return
			}
			a.cancel()
		})
	}
}

func (p *StreamPool[T]) serve(a *detailRun[T]) {
	err := p.run(a.ctx, func(v T) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if a.ctx.Err() != nil || a.published {
			return
		}
		a.value, a.published = v, true
		close(a.ready)
	})
	p.mu.Lock()
	defer p.mu.Unlock()
	if a.ctx.Err() == nil {
		// Only transient failures are eligible for another demand-driven attempt.
		switch {
		case errors.Is(err, ErrBusy):
			p.retry = time.Now().Add(min(p.opts.RetryAfter, time.Second))
		case errors.Is(err, Unavailable), errors.Is(err, TimedOut), errors.Is(err, context.DeadlineExceeded):
			p.retry = time.Now().Add(p.opts.RetryAfter)
		default:
			p.run = nil
		}
	}
	a.cancel()
	if a.timer != nil {
		a.timer.Stop()
	}
	p.active = nil
	close(a.done)
}

// Acquire waits up to the caller's deadline, sharing an in-flight open.
// It returns the base immediately on failure or cooldown. Always call release.
// Disconnect and pool shutdown override all leases.
func (p *StreamPool[T]) Acquire(ctx context.Context) (value T, detail bool, release func()) {
	fallback := func() {}
	if ctx.Err() != nil {
		return p.base, false, fallback
	}
	a := p.demand()
	if a == nil {
		return p.base, false, fallback
	}
	select {
	case <-ctx.Done():
		return p.base, false, fallback
	case <-a.ctx.Done():
		return p.base, false, fallback
	case <-a.ready:
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if ctx.Err() != nil || a.ctx.Err() != nil || p.active != a {
		return p.base, false, fallback
	}
	a.readers++
	return a.value, true, sync.OnceFunc(func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		a.readers--
		if a.readers == 0 && p.active == a && a.ctx.Err() == nil {
			p.touch(a, time.Now())
		}
	})
}

// Close cancels pending opens and waits for detail transport cleanup. The
// permanent feed remains owned by the caller.
func (p *StreamPool[T]) Close() {
	p.cancel()
	p.mu.Lock()
	a := p.active
	p.mu.Unlock()
	if a != nil {
		<-a.done
	}
}
