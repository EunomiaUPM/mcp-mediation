package core

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

type StatusConfig struct {
	BaseURL          string
	AuthMode         string
	Interval         time.Duration
	IntervalWhenDown time.Duration
	FailuresToDown   int
	DegradedLatency  time.Duration
	ProbeSample      time.Duration
}

// StatusMonitor runs the prober and the connection state machine (flow F6).
type StatusMonitor struct {
	conn   Connector
	store  Store
	clock  Clock
	log    *slog.Logger
	cfg    StatusConfig
	expiry func() *time.Time

	mu          sync.RWMutex
	status      ConnectorStatus
	lastStored  time.Time
	lastStoredS string
	subs        []func(StateTransition, ConnectorStatus)
	probeHook   func(ProbeResult)
	refresh     chan chan struct{}
}

func NewStatusMonitor(conn Connector, store Store, clock Clock, log *slog.Logger, cfg StatusConfig) *StatusMonitor {
	if cfg.FailuresToDown <= 0 {
		cfg.FailuresToDown = 3
	}
	return &StatusMonitor{
		conn: conn, store: store, clock: clock, log: log, cfg: cfg,
		status:  ConnectorStatus{State: StateUnknown, BaseURL: cfg.BaseURL, AuthMode: cfg.AuthMode},
		refresh: make(chan chan struct{}),
	}
}

// OnTransition registers a subscriber called on every state change.
func (m *StatusMonitor) OnTransition(f func(StateTransition, ConnectorStatus)) {
	m.mu.Lock()
	m.subs = append(m.subs, f)
	m.mu.Unlock()
}

// OnProbe registers a hook called after every probe (metrics).
func (m *StatusMonitor) OnProbe(f func(ProbeResult)) { m.probeHook = f }

// TokenExpiry lets the monitor report when the connector token expires.
func (m *StatusMonitor) TokenExpiry(f func() *time.Time) { m.expiry = f }

func (m *StatusMonitor) Current() ConnectorStatus {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s := m.status
	if m.expiry != nil {
		if t := m.expiry(); t != nil {
			left := int64(time.Until(*t).Seconds())
			s.TokenExpiresInS = &left
		}
	}
	return s
}

// Gate rejects tool calls that cannot succeed in the current state.
func (m *StatusMonitor) Gate() error {
	switch m.Current().State {
	case StateDown:
		return Errf(CodeConnectorUnavailable, "the ds-agent connector is DOWN").
			WithHint("call connector_status for details; retry later")
	case StateUnauthorized:
		return Errf(CodeConnectorUnauthorized, "the ds-agent rejects this server's credentials").
			WithHint("an operator must fix connector.auth")
	}
	return nil
}

// Run probes until ctx ends; an initial probe runs synchronously first.
func (m *StatusMonitor) Run(ctx context.Context) {
	for {
		interval := m.cfg.Interval
		if m.Current().State == StateDown && m.cfg.IntervalWhenDown > 0 {
			interval = m.cfg.IntervalWhenDown
		}
		select {
		case <-ctx.Done():
			return
		case done := <-m.refresh:
			m.ProbeNow(ctx, "probe")
			close(done)
		case <-m.clock.After(interval):
			m.ProbeNow(ctx, "probe")
		}
	}
}

// Refresh asks the running loop for an immediate probe and waits for it.
func (m *StatusMonitor) Refresh(ctx context.Context) {
	done := make(chan struct{})
	select {
	case m.refresh <- done:
		select {
		case <-done:
		case <-ctx.Done():
		}
	case <-ctx.Done():
	case <-time.After(50 * time.Millisecond):
		m.ProbeNow(ctx, "probe") // loop not running (tests, startup)
	}
}

// ProbeNow runs one probe and applies the state machine.
func (m *StatusMonitor) ProbeNow(ctx context.Context, cause string) ConnectorStatus {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	r := m.conn.Probe(pctx)
	if r.At.IsZero() {
		r.At = m.clock.Now()
	}
	if m.probeHook != nil {
		m.probeHook(r)
	}

	m.mu.Lock()
	prev := m.status
	s := prev
	at := r.At
	s.LastProbeAt = &at
	s.LatencyMS = r.Latency.Milliseconds()
	s.Circuits = r.Circuits
	if len(r.DSPVersions) > 0 {
		s.DSPVersions = r.DSPVersions
	}
	if r.Participant != nil {
		s.Participant = r.Participant
	}
	switch {
	case !r.HealthOK:
		s.ConsecutiveFailures++
		s.LastError = r.Err
		if s.ConsecutiveFailures >= m.cfg.FailuresToDown || prev.State == StateUnknown || prev.State == StateDown {
			s.State = StateDown
		} else {
			s.State = StateDegraded
		}
	case r.AuthOK != nil && !*r.AuthOK:
		s.ConsecutiveFailures = 0
		s.LastError = r.AuthErr
		s.State = StateUnauthorized
	default:
		s.ConsecutiveFailures = 0
		s.LastOKAt = &at
		s.LastError = ""
		s.State = StateUp
		if (m.cfg.DegradedLatency > 0 && r.Latency > m.cfg.DegradedLatency) || anyOpen(r.Circuits) {
			s.State = StateDegraded
			if anyOpen(r.Circuits) {
				s.LastError = "a circuit of the ds-agent is open"
			} else {
				s.LastError = "probe latency above threshold"
			}
		}
	}
	m.status = s
	store := m.shouldStore(s, at)
	m.mu.Unlock()

	if store && m.store != nil {
		if err := m.store.RecordProbe(ctx, r, s.State); err != nil {
			m.log.Warn("storing probe failed", "error", err)
		}
	}
	if prev.State != s.State {
		m.transition(ctx, prev.State, s, cause, s.LastError)
	}
	return s
}

func (m *StatusMonitor) shouldStore(s ConnectorStatus, at time.Time) bool {
	key := s.State + "|" + s.LastError
	if key != m.lastStoredS || m.cfg.ProbeSample <= 0 || at.Sub(m.lastStored) >= m.cfg.ProbeSample {
		m.lastStoredS, m.lastStored = key, at
		return true
	}
	return false
}

// ReportFailure feeds tool-call outcomes back into the state machine.
func (m *StatusMonitor) ReportFailure(ctx context.Context, err error) {
	e := AsError(err)
	if e == nil {
		return
	}
	switch e.Code {
	case CodeConnectorUnauthorized:
		m.force(ctx, StateUnauthorized, e.Message)
	case CodeConnectorUnavailable:
		m.mu.Lock()
		m.status.ConsecutiveFailures++
		n := m.status.ConsecutiveFailures
		m.mu.Unlock()
		if n >= m.cfg.FailuresToDown {
			m.force(ctx, StateDown, e.Message)
		} else if m.Current().State == StateUp {
			m.force(ctx, StateDegraded, e.Message)
		}
	}
}

func (m *StatusMonitor) force(ctx context.Context, state, detail string) {
	m.mu.Lock()
	prev := m.status
	if prev.State == state {
		m.mu.Unlock()
		return
	}
	m.status.State = state
	m.status.LastError = detail
	s := m.status
	m.mu.Unlock()
	m.transition(ctx, prev.State, s, "invocation", detail)
}

func (m *StatusMonitor) transition(ctx context.Context, from string, s ConnectorStatus, cause, detail string) {
	t := StateTransition{At: m.clock.Now(), From: from, To: s.State, Cause: cause, Detail: detail}
	m.log.Info("connector state changed", "from", from, "to", s.State, "cause", cause, "detail", detail)
	if m.store != nil {
		if err := m.store.RecordTransition(ctx, t); err != nil {
			m.log.Warn("storing transition failed", "error", err)
		}
	}
	m.mu.RLock()
	subs := append([]func(StateTransition, ConnectorStatus){}, m.subs...)
	m.mu.RUnlock()
	for _, f := range subs {
		f(t, s)
	}
}

func anyOpen(cs []Circuit) bool {
	for _, c := range cs {
		if c.State == "open" || c.State == "Open" || c.State == "OPEN" {
			return true
		}
	}
	return false
}
