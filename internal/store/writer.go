package store

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

// Writer moves audit writes off the request path: events are queued and flushed in batches.
type Writer struct {
	store   core.Store
	log     *slog.Logger
	ch      chan event
	onError func()
	wg      sync.WaitGroup
	mu      sync.RWMutex // guards closed against sends racing with Close
	closed  bool
}

type event struct {
	inv   *core.Invocation
	calls []core.UpstreamCall
}

func NewWriter(s core.Store, log *slog.Logger, onError func()) *Writer {
	w := &Writer{store: s, log: log, ch: make(chan event, 1024), onError: onError}
	w.wg.Add(1)
	go w.loop()
	return w
}

// Invocation queues an invocation row (insert or update by id) with its upstream calls.
func (w *Writer) Invocation(inv core.Invocation, calls []core.UpstreamCall) {
	w.mu.RLock()
	defer w.mu.RUnlock()
	if w.closed {
		return
	}
	select {
	case w.ch <- event{inv: &inv, calls: calls}:
	default:
		w.log.Warn("audit queue full, dropping event", "invocation", inv.ID)
		if w.onError != nil {
			w.onError()
		}
	}
}

func (w *Writer) loop() {
	defer w.wg.Done()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	var batch []event
	flush := func() {
		if len(batch) == 0 {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		for _, e := range batch {
			if e.inv != nil {
				if err := w.store.RecordInvocation(ctx, *e.inv); err != nil {
					w.fail(err)
				}
			}
			if err := w.store.RecordUpstreamCalls(ctx, e.calls); err != nil {
				w.fail(err)
			}
		}
		cancel()
		batch = batch[:0]
	}
	for {
		select {
		case e, ok := <-w.ch:
			if !ok {
				flush()
				return
			}
			batch = append(batch, e)
			if len(batch) >= 100 {
				flush()
			}
		case <-tick.C:
			flush()
		}
	}
}

func (w *Writer) fail(err error) {
	w.log.Warn("audit write failed", "error", err)
	if w.onError != nil {
		w.onError()
	}
}

// Close drains the queue; later calls and late events are ignored.
func (w *Writer) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	close(w.ch)
	w.mu.Unlock()
	w.wg.Wait()
}
