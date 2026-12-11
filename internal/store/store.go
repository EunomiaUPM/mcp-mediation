// Package store persists invocations, operations and connector state in SQLite or Postgres.
package store

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // postgres driver
	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // sqlite driver, no CGO

	"github.com/eunomia-upm/mcp-dsagent/internal/core"
)

//go:embed migrations
var migrations embed.FS

// timeLayout is fixed-width so that SQLite text comparisons order correctly.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// SQL implements core.Store for both dialects.
type SQL struct {
	db      *sql.DB
	dialect string
}

var _ core.Store = (*SQL)(nil)

// sqlitePath extracts the file path of a SQLite DSN; empty for in-memory databases.
func sqlitePath(dsn string) string {
	path, _, _ := strings.Cut(strings.TrimPrefix(dsn, "file:"), "?")
	if path == "" || strings.HasPrefix(path, ":memory:") {
		return ""
	}
	return path
}

// Open connects and runs the embedded migrations.
func Open(ctx context.Context, driver, dsn string) (*SQL, error) {
	name := driver
	if driver == "postgres" {
		name = "pgx"
	}
	if driver == "sqlite" {
		// A fresh install (e.g. the Claude Desktop extension) has no data folder yet.
		if path := sqlitePath(dsn); path != "" {
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				return nil, fmt.Errorf("store: %w", err)
			}
		}
	}
	db, err := sql.Open(name, dsn)
	if err != nil {
		return nil, err
	}
	if driver == "sqlite" {
		db.SetMaxOpenConns(1) // one writer; WAL lets readers in
	}
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("store: %w", err)
	}
	s := &SQL{db: db, dialect: driver}
	if err := s.Migrate(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQL) Migrate(ctx context.Context) error {
	sub, err := fs.Sub(migrations, "migrations/"+s.dialect)
	if err != nil {
		return err
	}
	d := goose.DialectSQLite3
	if s.dialect == "postgres" {
		d = goose.DialectPostgres
	}
	p, err := goose.NewProvider(d, s.db, sub)
	if err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	if _, err := p.Up(ctx); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	return nil
}

func (s *SQL) Close() error                   { return s.db.Close() }
func (s *SQL) Ping(ctx context.Context) error { return s.db.PingContext(ctx) }

// q rewrites ? placeholders to $n for Postgres.
func (s *SQL) q(query string) string {
	if s.dialect != "postgres" {
		return query
	}
	var b strings.Builder
	n := 0
	for _, r := range query {
		if r == '?' {
			n++
			b.WriteString("$" + strconv.Itoa(n))
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func ts(t time.Time) any {
	if t.IsZero() {
		return nil
	}
	return t.UTC().Format(timeLayout)
}

func tsp(t *time.Time) any {
	if t == nil {
		return nil
	}
	return ts(*t)
}

// timeCol scans TEXT (SQLite) or TIMESTAMPTZ (Postgres) columns.
type timeCol struct{ t *time.Time }

func (c timeCol) Scan(v any) error {
	switch x := v.(type) {
	case nil:
		return nil
	case time.Time:
		*c.t = x.UTC()
	case string:
		return c.parse(x)
	case []byte:
		return c.parse(string(x))
	default:
		return fmt.Errorf("unsupported time value %T", v)
	}
	return nil
}

func (c timeCol) parse(s string) error {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return err
	}
	*c.t = t.UTC()
	return nil
}

type nullTime struct{ t **time.Time }

func (c nullTime) Scan(v any) error {
	if v == nil {
		*c.t = nil
		return nil
	}
	var t time.Time
	if err := (timeCol{&t}).Scan(v); err != nil {
		return err
	}
	*c.t = &t
	return nil
}

func ns(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *SQL) RecordInvocation(ctx context.Context, inv core.Invocation) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO invocations (id, session_id, client_name, client_version, transport, tool,
  args_json, args_hash, status, error_code, error_message, result_summary, result_bytes, truncated, upstream_count,
  connector_state, trace_id, started_at, finished_at, duration_ms)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (id) DO UPDATE SET status = excluded.status, error_code = excluded.error_code,
  error_message = excluded.error_message, result_summary = excluded.result_summary, result_bytes = excluded.result_bytes,
  truncated = excluded.truncated, upstream_count = excluded.upstream_count, finished_at = excluded.finished_at,
  duration_ms = excluded.duration_ms`),
		inv.ID, inv.SessionID, ns(inv.ClientName), ns(inv.ClientVersion), inv.Transport, inv.Tool, ns(inv.ArgsJSON),
		inv.ArgsHash, inv.Status, ns(inv.ErrorCode), ns(inv.ErrorMessage), ns(inv.ResultSummary), inv.ResultBytes,
		b2i(inv.Truncated), inv.UpstreamCount, ns(inv.ConnectorState), ns(inv.TraceID), ts(inv.StartedAt),
		tsp(inv.FinishedAt), inv.DurationMS)
	return err
}

func (s *SQL) RecordUpstreamCalls(ctx context.Context, calls []core.UpstreamCall) error {
	if len(calls) == 0 {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // no-op after commit
	stmt, err := tx.PrepareContext(ctx, s.q(`INSERT INTO upstream_calls
  (invocation_id, method, route, status_code, attempt, duration_ms, error, at) VALUES (?,?,?,?,?,?,?,?)`))
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range calls {
		if _, err := stmt.ExecContext(ctx, ns(c.InvocationID), c.Method, c.Route, c.StatusCode, c.Attempt,
			c.Duration.Milliseconds(), ns(c.Error), ts(c.At)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

const invCols = `id, session_id, COALESCE(client_name,''), COALESCE(client_version,''), transport, tool,
  COALESCE(args_json,''), args_hash, status, COALESCE(error_code,''), COALESCE(error_message,''),
  COALESCE(result_summary,''), result_bytes, truncated, upstream_count, COALESCE(connector_state,''),
  COALESCE(trace_id,''), started_at, finished_at, duration_ms`

func scanInvocation(sc interface{ Scan(...any) error }) (core.Invocation, error) {
	var inv core.Invocation
	var trunc int
	err := sc.Scan(&inv.ID, &inv.SessionID, &inv.ClientName, &inv.ClientVersion, &inv.Transport, &inv.Tool,
		&inv.ArgsJSON, &inv.ArgsHash, &inv.Status, &inv.ErrorCode, &inv.ErrorMessage, &inv.ResultSummary,
		&inv.ResultBytes, &trunc, &inv.UpstreamCount, &inv.ConnectorState, &inv.TraceID,
		timeCol{&inv.StartedAt}, nullTime{&inv.FinishedAt}, &inv.DurationMS)
	inv.Truncated = trunc != 0
	return inv, err
}

func (s *SQL) ListInvocations(ctx context.Context, f core.InvocationFilter) ([]core.Invocation, error) {
	where, args := []string{"1=1"}, []any{}
	if f.Tool != "" {
		where, args = append(where, "tool = ?"), append(args, f.Tool)
	}
	if f.Status != "" {
		where, args = append(where, "status = ?"), append(args, f.Status)
	}
	if f.SessionID != "" {
		where, args = append(where, "session_id = ?"), append(args, f.SessionID)
	}
	if !f.Since.IsZero() {
		where, args = append(where, "started_at >= ?"), append(args, ts(f.Since))
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 50
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT "+invCols+" FROM invocations WHERE "+strings.Join(where, " AND ")+
		" ORDER BY started_at DESC LIMIT "+strconv.Itoa(limit)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Invocation{}
	for rows.Next() {
		inv, err := scanInvocation(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *SQL) GetInvocation(ctx context.Context, id string) (*core.Invocation, []core.UpstreamCall, error) {
	inv, err := scanInvocation(s.db.QueryRowContext(ctx, s.q("SELECT "+invCols+" FROM invocations WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT COALESCE(invocation_id,''), method, route, COALESCE(status_code,0), attempt,
  duration_ms, COALESCE(error,''), at FROM upstream_calls WHERE invocation_id = ? ORDER BY id`), id)
	if err != nil {
		return &inv, nil, err
	}
	defer rows.Close()
	var calls []core.UpstreamCall
	for rows.Next() {
		var c core.UpstreamCall
		if err := rows.Scan(&c.InvocationID, &c.Method, &c.Route, &c.StatusCode, &c.Attempt, &c.DurationMS, &c.Error,
			timeCol{&c.At}); err != nil {
			return &inv, nil, err
		}
		calls = append(calls, c)
	}
	return &inv, calls, rows.Err()
}

func (s *SQL) UpsertOperation(ctx context.Context, op core.Operation) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO operations (id, kind, provider_did, dataset_id, offer_id, agreement_id,
  dataplane_id, state, state_reason, initiator, invocation_id, created_at, updated_at, closed_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)
ON CONFLICT (id) DO UPDATE SET agreement_id = COALESCE(excluded.agreement_id, operations.agreement_id),
  dataplane_id = COALESCE(excluded.dataplane_id, operations.dataplane_id), state = excluded.state,
  state_reason = excluded.state_reason, updated_at = excluded.updated_at,
  closed_at = COALESCE(excluded.closed_at, operations.closed_at)`),
		op.ID, op.Kind, op.ProviderDID, ns(op.DatasetID), ns(op.OfferID), ns(op.AgreementID), ns(op.DataplaneID), op.State,
		ns(op.StateReason), op.Initiator, ns(op.InvocationID), ts(op.CreatedAt), ts(op.UpdatedAt), tsp(op.ClosedAt))
	return err
}

const opCols = `id, kind, provider_did, COALESCE(dataset_id,''), COALESCE(offer_id,''), COALESCE(agreement_id,''),
  COALESCE(dataplane_id,''), state, COALESCE(state_reason,''), initiator, COALESCE(invocation_id,''), created_at,
  updated_at, closed_at`

func scanOp(sc interface{ Scan(...any) error }) (core.Operation, error) {
	var op core.Operation
	err := sc.Scan(&op.ID, &op.Kind, &op.ProviderDID, &op.DatasetID, &op.OfferID, &op.AgreementID, &op.DataplaneID,
		&op.State, &op.StateReason, &op.Initiator, &op.InvocationID, timeCol{&op.CreatedAt}, timeCol{&op.UpdatedAt},
		nullTime{&op.ClosedAt})
	return op, err
}

func (s *SQL) FindOperation(ctx context.Context, q core.OperationQuery) (*core.Operation, error) {
	where, args := []string{"kind = ?"}, []any{q.Kind}
	add := func(col, v string) {
		if v != "" {
			where, args = append(where, col+" = ?"), append(args, v)
		}
	}
	add("provider_did", q.ProviderDID)
	add("dataset_id", q.DatasetID)
	add("offer_id", q.OfferID)
	add("agreement_id", q.AgreementID)
	if len(q.States) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?,", len(q.States)), ",")
		where = append(where, "state IN ("+ph+")")
		for _, st := range q.States {
			args = append(args, st)
		}
	}
	op, err := scanOp(s.db.QueryRowContext(ctx, s.q("SELECT "+opCols+" FROM operations WHERE "+
		strings.Join(where, " AND ")+" ORDER BY updated_at DESC LIMIT 1"), args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (s *SQL) GetOperation(ctx context.Context, id string) (*core.Operation, error) {
	op, err := scanOp(s.db.QueryRowContext(ctx, s.q("SELECT "+opCols+" FROM operations WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &op, nil
}

func (s *SQL) ListOperations(ctx context.Context, f core.OperationFilter) ([]core.Operation, error) {
	where, args := []string{"1=1"}, []any{}
	if f.Kind != "" {
		where, args = append(where, "kind = ?"), append(args, f.Kind)
	}
	if f.State != "" {
		where, args = append(where, "state = ?"), append(args, f.State)
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT "+opCols+" FROM operations WHERE "+strings.Join(where, " AND ")+
		" ORDER BY updated_at DESC LIMIT "+strconv.Itoa(limit)), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.Operation{}
	for rows.Next() {
		op, err := scanOp(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *SQL) RecordProbe(ctx context.Context, p core.ProbeResult, state string) error {
	var auth any
	if p.AuthOK != nil {
		auth = b2i(*p.AuthOK)
	}
	circuits, _ := json.Marshal(p.Circuits)
	var participant any
	if p.Participant != nil {
		participant = p.Participant.ID
	}
	errText := strings.TrimSpace(p.Err + " " + p.AuthErr)
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO connector_probes (at, state, health_ok, auth_ok, latency_ms, circuits_json,
  dsp_versions, participant, error) VALUES (?,?,?,?,?,?,?,?,?)`),
		ts(p.At), state, b2i(p.HealthOK), auth, p.Latency.Milliseconds(), string(circuits),
		ns(strings.Join(p.DSPVersions, ",")), participant, ns(errText))
	return err
}

func (s *SQL) RecordTransition(ctx context.Context, t core.StateTransition) error {
	_, err := s.db.ExecContext(ctx, s.q(`INSERT INTO connector_state_transitions (at, from_state, to_state, cause, detail)
VALUES (?,?,?,?,?)`), ts(t.At), t.From, t.To, t.Cause, ns(t.Detail))
	return err
}

func (s *SQL) RecentTransitions(ctx context.Context, limit int) ([]core.StateTransition, error) {
	if limit <= 0 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `SELECT at, from_state, to_state, cause, COALESCE(detail,'')
FROM connector_state_transitions ORDER BY id DESC LIMIT `+strconv.Itoa(limit))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []core.StateTransition{}
	for rows.Next() {
		var t core.StateTransition
		if err := rows.Scan(timeCol{&t.At}, &t.From, &t.To, &t.Cause, &t.Detail); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Purge removes audit rows older than the retention windows; open operations are kept.
func (s *SQL) Purge(ctx context.Context, invBefore, stateBefore time.Time) (int64, error) {
	var total int64
	stmts := []struct {
		q   string
		arg any
	}{
		{"DELETE FROM upstream_calls WHERE at < ?", ts(invBefore)},
		{"DELETE FROM invocations WHERE started_at < ?", ts(invBefore)},
		{"DELETE FROM connector_probes WHERE at < ?", ts(stateBefore)},
		{"DELETE FROM connector_state_transitions WHERE at < ?", ts(stateBefore)},
		{"DELETE FROM operations WHERE closed_at IS NOT NULL AND closed_at < ?", ts(stateBefore)},
	}
	for _, st := range stmts {
		res, err := s.db.ExecContext(ctx, s.q(st.q), st.arg)
		if err != nil {
			return total, err
		}
		n, _ := res.RowsAffected()
		total += n
	}
	return total, nil
}
