package core

import (
	"context"
	"sync"
)

type ctxKey int

const (
	keyInvocation ctxKey = iota
	keyRecorder
)

// WithInvocation attaches the invocation id and an upstream-call recorder to ctx.
func WithInvocation(ctx context.Context, id string) (context.Context, *Recorder) {
	r := &Recorder{}
	ctx = context.WithValue(ctx, keyInvocation, id)
	return context.WithValue(ctx, keyRecorder, r), r
}

func InvocationID(ctx context.Context) string {
	s, _ := ctx.Value(keyInvocation).(string)
	return s
}

// Recorder collects the ds-agent calls made on behalf of one invocation.
type Recorder struct {
	mu    sync.Mutex
	calls []UpstreamCall
	steps []string
}

func RecorderFrom(ctx context.Context) *Recorder {
	r, _ := ctx.Value(keyRecorder).(*Recorder)
	return r
}

func (r *Recorder) Add(c UpstreamCall) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.calls = append(r.calls, c)
	r.mu.Unlock()
}

func (r *Recorder) Calls() []UpstreamCall {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]UpstreamCall(nil), r.calls...)
}

// Step records a human-readable step of an orchestrated call.
func Step(ctx context.Context, s string) {
	if r := RecorderFrom(ctx); r != nil {
		r.mu.Lock()
		r.steps = append(r.steps, s)
		r.mu.Unlock()
	}
}

func (r *Recorder) Steps() []string {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.steps...)
}
