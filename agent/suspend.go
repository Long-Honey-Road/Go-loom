package agent

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Long-Honey-Road/Go-loom/model"
)

type suspensionKey struct{}

// Suspend waits while the current turn yields resources through Turn.Yield.
// Without a yield hook, it waits with the supplied context.
func Suspend(ctx context.Context, wait func(context.Context) error) error {
	if suspend, ok := ctx.Value(suspensionKey{}).(func(context.Context, func(context.Context) error) error); ok {
		return suspend(ctx, wait)
	}
	return wait(ctx)
}

type modelLease struct {
	model.Model
	provider model.Provider
	free     func()
}

func (l *modelLease) acquire(ctx context.Context, waiting func()) error {
	if l.provider == nil {
		return ctx.Err()
	}
	m, release, err := l.provider.Acquire(ctx, waiting)
	if err != nil {
		return err
	}
	l.Model, l.free = m, release
	return nil
}

func (l *modelLease) release() {
	if l.free != nil {
		l.free()
		l.free = nil
	}
}

func suspendableContext(ctx context.Context, timeout time.Duration, t Turn, lease *modelLease) (context.Context, func()) {
	turnCtx, cancel := context.WithCancelCause(ctx)
	budget := activeBudget{remaining: timeout, cancel: cancel}
	budget.resume()
	suspend := func(waitCtx context.Context, wait func(context.Context) error) error {
		if err := waitCtx.Err(); err != nil {
			return err
		}
		if !budget.pause() {
			return errors.New("tool wait is already suspended")
		}
		if err := turnCtx.Err(); err != nil {
			return err
		}
		lease.release()
		waitErr := t.Yield(turnCtx, func(yieldCtx context.Context) error {
			ctx, end := context.WithCancel(waitCtx)
			stop := context.AfterFunc(yieldCtx, end)
			defer end()
			defer stop()
			if yieldCtx.Err() != nil {
				end()
			}
			return wait(ctx)
		})
		if err := turnCtx.Err(); err != nil {
			return err
		}
		if err := lease.acquire(turnCtx, t.Stream.Waiting); err != nil {
			cancel(fmt.Errorf("reacquire model: %w", err))
			return err
		}
		budget.resume()
		return waitErr
	}
	return context.WithValue(turnCtx, suspensionKey{}, suspend), func() {
		cancel(nil)
		budget.pause()
	}
}

type activeBudget struct {
	mu        sync.Mutex
	remaining time.Duration
	since     time.Time
	timer     *time.Timer
	epoch     uint64
	cancel    context.CancelCauseFunc
}

func (b *activeBudget) resume() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.since = time.Now()
	b.epoch++
	epoch := b.epoch
	if b.remaining <= 0 {
		b.cancel(errors.Join(ErrTurnTimeout, context.DeadlineExceeded))
		return
	}
	b.timer = time.AfterFunc(b.remaining, func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if b.epoch == epoch {
			b.cancel(errors.Join(ErrTurnTimeout, context.DeadlineExceeded))
		}
	})
}

func (b *activeBudget) pause() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.since.IsZero() {
		return false
	}
	b.epoch++
	if b.timer != nil {
		b.timer.Stop()
		b.timer = nil
	}
	b.remaining -= time.Since(b.since)
	b.since = time.Time{}
	if b.remaining <= 0 {
		b.cancel(errors.Join(ErrTurnTimeout, context.DeadlineExceeded))
	}
	return true
}
