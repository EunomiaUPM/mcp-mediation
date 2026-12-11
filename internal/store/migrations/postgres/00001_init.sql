-- +goose Up
CREATE TABLE invocations (
  id              TEXT PRIMARY KEY,
  session_id      TEXT NOT NULL,
  client_name     TEXT,
  client_version  TEXT,
  transport       TEXT NOT NULL,
  tool            TEXT NOT NULL,
  args_json       TEXT,
  args_hash       TEXT NOT NULL,
  status          TEXT NOT NULL,
  error_code      TEXT,
  error_message   TEXT,
  result_summary  TEXT,
  result_bytes    INTEGER NOT NULL DEFAULT 0,
  truncated       INTEGER NOT NULL DEFAULT 0,
  upstream_count  INTEGER NOT NULL DEFAULT 0,
  connector_state TEXT,
  trace_id        TEXT,
  started_at      TIMESTAMPTZ NOT NULL,
  finished_at     TIMESTAMPTZ,
  duration_ms     INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX idx_inv_started ON invocations(started_at);
CREATE INDEX idx_inv_tool_status ON invocations(tool, status);
CREATE INDEX idx_inv_session ON invocations(session_id);

CREATE TABLE upstream_calls (
  id            BIGSERIAL PRIMARY KEY,
  invocation_id TEXT REFERENCES invocations(id) ON DELETE CASCADE,
  method        TEXT NOT NULL,
  route         TEXT NOT NULL,
  status_code   INTEGER,
  attempt       INTEGER NOT NULL DEFAULT 1,
  duration_ms   INTEGER NOT NULL,
  error         TEXT,
  at            TIMESTAMPTZ NOT NULL
);
CREATE INDEX idx_up_inv ON upstream_calls(invocation_id);

CREATE TABLE operations (
  id            TEXT PRIMARY KEY,
  kind          TEXT NOT NULL,
  provider_did  TEXT NOT NULL,
  dataset_id    TEXT,
  offer_id      TEXT,
  agreement_id  TEXT,
  dataplane_id  TEXT,
  state         TEXT NOT NULL,
  state_reason  TEXT,
  initiator     TEXT NOT NULL DEFAULT 'mcp',
  invocation_id TEXT,
  created_at    TIMESTAMPTZ NOT NULL,
  updated_at    TIMESTAMPTZ NOT NULL,
  closed_at     TIMESTAMPTZ
);
CREATE INDEX idx_op_lookup ON operations(kind, provider_did, dataset_id, state);
CREATE INDEX idx_op_agreement ON operations(agreement_id);

CREATE TABLE connector_probes (
  id            BIGSERIAL PRIMARY KEY,
  at            TIMESTAMPTZ NOT NULL,
  state         TEXT NOT NULL,
  health_ok     INTEGER NOT NULL,
  auth_ok       INTEGER,
  latency_ms    INTEGER,
  circuits_json TEXT,
  dsp_versions  TEXT,
  participant   TEXT,
  error         TEXT
);
CREATE INDEX idx_probe_at ON connector_probes(at);

CREATE TABLE connector_state_transitions (
  id         BIGSERIAL PRIMARY KEY,
  at         TIMESTAMPTZ NOT NULL,
  from_state TEXT NOT NULL,
  to_state   TEXT NOT NULL,
  cause      TEXT NOT NULL,
  detail     TEXT
);
CREATE INDEX idx_tr_at ON connector_state_transitions(at);

-- +goose Down
DROP TABLE connector_state_transitions;
DROP TABLE connector_probes;
DROP TABLE operations;
DROP TABLE upstream_calls;
DROP TABLE invocations;
