-- Phase 1: platform primitives

CREATE EXTENSION IF NOT EXISTS citext;
CREATE EXTENSION IF NOT EXISTS pg_trgm;

CREATE OR REPLACE FUNCTION set_updated_at() RETURNS trigger AS $$
BEGIN
  NEW.updated_at := now();
  RETURN NEW;
END $$ LANGUAGE plpgsql;

CREATE OR REPLACE FUNCTION forbid_update_delete() RETURNS trigger AS $$
BEGIN
  RAISE EXCEPTION 'table % is append-only (% forbidden)', TG_TABLE_NAME, TG_OP
    USING ERRCODE = 'check_violation';
END $$ LANGUAGE plpgsql;

CREATE TABLE system_settings (
  key        text PRIMARY KEY,
  value      jsonb NOT NULL,
  updated_by uuid NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO system_settings (key, value) VALUES
  ('project_denylist', '["talimger", "bilim shynyna", "bilimshynyna", "globalink"]'::jsonb),
  ('host_denylist', '[]'::jsonb),
  ('customer_approval.recorded_external_enabled', 'false'::jsonb),
  ('maintenance_mode', 'false'::jsonb);

CREATE TABLE jobs (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  kind         text NOT NULL,
  payload      jsonb NOT NULL DEFAULT '{}'::jsonb,
  priority     int NOT NULL DEFAULT 100,
  status       text NOT NULL DEFAULT 'PENDING'
               CHECK (status IN ('PENDING','RUNNING','SUCCEEDED','FAILED','CANCELLED')),
  attempts     int NOT NULL DEFAULT 0,
  max_attempts int NOT NULL DEFAULT 5,
  run_at       timestamptz NOT NULL DEFAULT now(),
  locked_until timestamptz NULL,
  locked_by    text NULL,
  last_error   text NULL,
  dedup_key    text NULL UNIQUE,
  created_at   timestamptz NOT NULL DEFAULT now(),
  finished_at  timestamptz NULL
);
CREATE INDEX ix_jobs_pending ON jobs (priority, run_at) WHERE status = 'PENDING';
CREATE INDEX ix_jobs_running ON jobs (locked_until) WHERE status = 'RUNNING';

CREATE TABLE system_events (
  id             bigserial PRIMARY KEY,
  event_type     text NOT NULL,
  aggregate_type text NOT NULL,
  aggregate_id   uuid NULL,
  project_id     uuid NULL,
  payload        jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at    timestamptz NOT NULL DEFAULT now(),
  dispatched_at  timestamptz NULL
);
CREATE INDEX ix_system_events_undispatched ON system_events (id) WHERE dispatched_at IS NULL;

CREATE TABLE idempotency_keys (
  scope           text NOT NULL,
  key             text NOT NULL,
  request_hash    bytea NOT NULL,
  response_status int NOT NULL,
  response_body   jsonb NOT NULL,
  created_at      timestamptz NOT NULL DEFAULT now(),
  expires_at      timestamptz NOT NULL DEFAULT now() + interval '7 days',
  PRIMARY KEY (scope, key)
);
