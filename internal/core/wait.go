package core

import (
	"context"
	"time"
)

// Backoff is a capped exponential polling schedule.
type Backoff struct {
	Initial time.Duration
	Max     time.Duration
}

// WaitUntil polls fetch until stable returns true, the budget runs out or ctx ends.
// It returns the last value seen and whether it was stable.
func WaitUntil[T any](ctx context.Context, clock Clock, budget time.Duration, b Backoff,
	fetch func(context.Context) (T, error), stable func(T) bool) (T, bool, error) {
	deadline := clock.Now().Add(budget)
	delay := b.Initial
	if delay <= 0 {
		delay = 250 * time.Millisecond
	}
	for {
		v, err := fetch(ctx)
		if err != nil {
			return v, false, err
		}
		if stable(v) {
			return v, true, nil
		}
		remaining := deadline.Sub(clock.Now())
		if remaining <= 0 {
			return v, false, nil
		}
		if delay > remaining {
			delay = remaining
		}
		select {
		case <-ctx.Done():
			return v, false, ctx.Err()
		case <-clock.After(delay):
		}
		delay *= 2
		if b.Max > 0 && delay > b.Max {
			delay = b.Max
		}
	}
}
