-- Phase 13-14: optional AI layer, model router, budget enforcement

CREATE TABLE ai_providers (
  code              text PRIMARY KEY,
  name              text NOT NULL,
  enabled           boolean NOT NULL DEFAULT true,
  health_status     text NOT NULL DEFAULT 'UNKNOWN' CHECK (health_status IN ('UNKNOWN','HEALTHY','DEGRADED','DOWN')),
  circuit_state     text NOT NULL DEFAULT 'CLOSED' CHECK (circuit_state IN ('CLOSED','OPEN','HALF_OPEN')),
  circuit_opened_at timestamptz NULL,
  last_error        text NULL,
  updated_at        timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ai_providers (code, name) VALUES ('MOCK', 'Mock AI provider (test responses)'), ('ANTHROPIC', 'Anthropic Claude API');

CREATE TABLE ai_models (
  id                 text PRIMARY KEY,
  provider_code      text NOT NULL REFERENCES ai_providers(code),
  display_name       text NOT NULL,
  tier               text NOT NULL CHECK (tier IN ('STANDARD','COMPLEX')),
  max_context_tokens int NOT NULL DEFAULT 200000,
  max_output_tokens  int NOT NULL DEFAULT 16000,
  enabled            boolean NOT NULL DEFAULT true,
  is_test            boolean NOT NULL DEFAULT false
);
-- Model IDs per spec (Sonnet 5 / Opus 4.8). See OPEN_QUESTIONS OQ-12.
INSERT INTO ai_models (id, provider_code, display_name, tier, max_context_tokens, max_output_tokens, is_test) VALUES
  ('claude-sonnet-5', 'ANTHROPIC', 'Claude Sonnet 5', 'STANDARD', 1000000, 16000, false),
  ('claude-opus-4-8', 'ANTHROPIC', 'Claude Opus 4.8', 'COMPLEX', 1000000, 16000, false),
  ('mock-standard', 'MOCK', 'Mock Standard (test)', 'STANDARD', 200000, 4000, true),
  ('mock-complex', 'MOCK', 'Mock Complex (test)', 'COMPLEX', 200000, 4000, true);

CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE ai_model_pricing (
  id                             uuid PRIMARY KEY DEFAULT uuidv7(),
  model_id                       text NOT NULL REFERENCES ai_models(id),
  effective_from                 timestamptz NOT NULL,
  effective_to                   timestamptz NULL,
  input_per_mtok_micro_usd       bigint NOT NULL CHECK (input_per_mtok_micro_usd >= 0),
  output_per_mtok_micro_usd      bigint NOT NULL CHECK (output_per_mtok_micro_usd >= 0),
  cache_write_per_mtok_micro_usd bigint NULL,
  cache_read_per_mtok_micro_usd  bigint NULL,
  currency                       text NOT NULL DEFAULT 'USD',
  source                         text NOT NULL DEFAULT 'SPEC_PLANNING' CHECK (source IN ('SPEC_PLANNING','PROVIDER_PRICE_LIST','OWNER_MANUAL')),
  changed_by                     uuid NULL REFERENCES users(id),
  created_at                     timestamptz NOT NULL DEFAULT now(),
  EXCLUDE USING gist (model_id WITH =, tstzrange(effective_from, effective_to) WITH &&)
);
-- Planning prices from the specification (§21.1). Conservative vs current list prices (OQ-12).
INSERT INTO ai_model_pricing (model_id, effective_from, input_per_mtok_micro_usd, output_per_mtok_micro_usd,
                              cache_write_per_mtok_micro_usd, cache_read_per_mtok_micro_usd, source) VALUES
  ('claude-sonnet-5', '2026-01-01T00:00:00Z', 3000000, 15000000, 3750000, 300000, 'SPEC_PLANNING'),
  ('claude-opus-4-8', '2026-01-01T00:00:00Z', 15000000, 75000000, 18750000, 1500000, 'SPEC_PLANNING'),
  ('mock-standard', '2026-01-01T00:00:00Z', 3000000, 15000000, NULL, NULL, 'SPEC_PLANNING'),
  ('mock-complex', '2026-01-01T00:00:00Z', 15000000, 75000000, NULL, NULL, 'SPEC_PLANNING');

CREATE TABLE ai_operation_routes (
  operation           text PRIMARY KEY,
  default_tier        text NOT NULL CHECK (default_tier IN ('STANDARD','COMPLEX')),
  escalation_allowed  boolean NOT NULL DEFAULT false,
  default_priority    text NOT NULL DEFAULT 'P2' CHECK (default_priority IN ('P1','P2','P3')),
  max_output_tokens   int NOT NULL DEFAULT 4000,
  enabled             boolean NOT NULL DEFAULT true,
  updated_by          uuid NULL REFERENCES users(id),
  updated_at          timestamptz NOT NULL DEFAULT now()
);
INSERT INTO ai_operation_routes (operation, default_tier, escalation_allowed, default_priority, max_output_tokens) VALUES
  ('TASK_CLASSIFICATION', 'STANDARD', false, 'P2', 1000),
  ('REQUIREMENT_EXTRACTION', 'STANDARD', false, 'P2', 3000),
  ('CLARIFICATION_GENERATION', 'STANDARD', false, 'P2', 2000),
  ('SPEC_DRAFT', 'STANDARD', false, 'P1', 8000),
  ('SPEC_REVIEW', 'STANDARD', false, 'P2', 4000),
  ('CODEBASE_ANALYSIS', 'STANDARD', false, 'P2', 4000),
  ('INCIDENT_TIMELINE_EXPLANATION', 'STANDARD', false, 'P2', 4000),
  ('ROOT_CAUSE_INVESTIGATION', 'STANDARD', true, 'P1', 6000),
  ('COMPLEX_ARCHITECTURE_ANALYSIS', 'COMPLEX', false, 'P2', 6000),
  ('LARGE_INTEGRATION_INVESTIGATION', 'STANDARD', true, 'P2', 6000),
  ('FINAL_COMPLEX_REVIEW', 'COMPLEX', false, 'P3', 6000),
  ('CODE_REVIEW', 'STANDARD', false, 'P3', 4000),
  ('GENERAL_CONSULTATION', 'STANDARD', false, 'P3', 2000);

CREATE TABLE ai_budget_periods (
  id                    uuid PRIMARY KEY DEFAULT uuidv7(),
  period_start          date NOT NULL UNIQUE,
  period_end            date NOT NULL,
  timezone              text NOT NULL DEFAULT 'Asia/Almaty',
  total_limit_micro_usd bigint NOT NULL CHECK (total_limit_micro_usd >= 0),
  spent_micro_usd       bigint NOT NULL DEFAULT 0 CHECK (spent_micro_usd >= 0),
  reserved_micro_usd    bigint NOT NULL DEFAULT 0 CHECK (reserved_micro_usd >= 0),
  thresholds_notified   int[] NOT NULL DEFAULT '{}',
  status                text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','CLOSED')),
  created_at            timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ai_budget_allocations (
  period_id          uuid NOT NULL REFERENCES ai_budget_periods(id),
  category           text NOT NULL CHECK (category IN ('STANDARD','COMPLEX','RESERVE')),
  limit_micro_usd    bigint NOT NULL CHECK (limit_micro_usd >= 0),
  spent_micro_usd    bigint NOT NULL DEFAULT 0,
  reserved_micro_usd bigint NOT NULL DEFAULT 0,
  PRIMARY KEY (period_id, category)
);

CREATE TABLE ai_settings (
  id                         int PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  ai_enabled                 boolean NOT NULL DEFAULT true,
  opus_enabled               boolean NOT NULL DEFAULT true,
  monthly_limit_micro_usd    bigint NOT NULL DEFAULT 50000000,
  daily_limit_micro_usd      bigint NULL,
  standard_share_micro_usd   bigint NOT NULL DEFAULT 35000000,
  complex_share_micro_usd    bigint NOT NULL DEFAULT 10000000,
  reserve_share_micro_usd    bigint NOT NULL DEFAULT 5000000,
  above_default_confirmed_by uuid NULL REFERENCES users(id),
  above_default_confirmed_at timestamptz NULL,
  updated_by                 uuid NULL REFERENCES users(id),
  updated_at                 timestamptz NOT NULL DEFAULT now(),
  CHECK (standard_share_micro_usd + complex_share_micro_usd + reserve_share_micro_usd = monthly_limit_micro_usd),
  CHECK (monthly_limit_micro_usd <= 50000000 OR above_default_confirmed_by IS NOT NULL)
);
INSERT INTO ai_settings (id) VALUES (1);

CREATE TABLE ai_user_budgets (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id         uuid NOT NULL REFERENCES users(id),
  period_kind     text NOT NULL CHECK (period_kind IN ('DAILY','MONTHLY')),
  model_id        text NULL REFERENCES ai_models(id),
  operation       text NULL,
  limit_micro_usd bigint NOT NULL CHECK (limit_micro_usd >= 0),
  set_by          uuid NOT NULL REFERENCES users(id),
  set_at          timestamptz NOT NULL DEFAULT now(),
  UNIQUE NULLS NOT DISTINCT (user_id, period_kind, model_id, operation)
);

CREATE TABLE ai_project_budgets (
  project_id      uuid PRIMARY KEY REFERENCES projects(id),
  limit_micro_usd bigint NOT NULL CHECK (limit_micro_usd >= 0),
  set_by          uuid NOT NULL REFERENCES users(id),
  set_at          timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ai_budget_exceptions (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  period_id        uuid NOT NULL REFERENCES ai_budget_periods(id),
  operation        text NULL,
  max_micro_usd    bigint NOT NULL,
  granted_by       uuid NOT NULL REFERENCES users(id),
  granted_at       timestamptz NOT NULL DEFAULT now(),
  used_by_run_id   uuid NULL,
  expires_at       timestamptz NOT NULL
);

CREATE TABLE ai_runs (
  id                     uuid PRIMARY KEY DEFAULT uuidv7(),
  idempotency_key        text NOT NULL UNIQUE,
  period_id              uuid NOT NULL REFERENCES ai_budget_periods(id),
  provider_code          text NOT NULL REFERENCES ai_providers(code),
  model_id               text NOT NULL REFERENCES ai_models(id),
  budget_category        text NOT NULL CHECK (budget_category IN ('STANDARD','COMPLEX','RESERVE')),
  operation              text NOT NULL,
  priority               text NOT NULL CHECK (priority IN ('P1','P2','P3')),
  project_id             uuid NULL REFERENCES projects(id),
  user_id                uuid NULL REFERENCES users(id),
  task_id                uuid NULL REFERENCES tasks(id),
  investigation_id       uuid NULL REFERENCES investigations(id),
  subject_type           text NULL,
  subject_id             uuid NULL,
  parent_run_id          uuid NULL REFERENCES ai_runs(id),
  escalation_reason      text NULL,
  status                 text NOT NULL CHECK (status IN ('RESERVED','RUNNING','SUCCEEDED','FAILED','CANCELLED','REJECTED_BUDGET','STALE_RESERVATION')),
  estimated_input_tokens int NOT NULL DEFAULT 0,
  max_output_tokens      int NOT NULL DEFAULT 0,
  reserved_micro_usd     bigint NOT NULL DEFAULT 0,
  input_tokens           int NULL,
  output_tokens          int NULL,
  cache_write_tokens     int NULL,
  cache_read_tokens      int NULL,
  actual_micro_usd       bigint NULL,
  pricing_id             uuid NOT NULL REFERENCES ai_model_pricing(id),
  currency               text NOT NULL DEFAULT 'USD',
  request_id             text NULL,
  provider_response_id   text NULL,
  duration_ms            int NULL,
  error_class            text NULL,
  error_message          text NULL,
  rejection_reason       text NULL,
  is_test                boolean NOT NULL DEFAULT false,
  input_hash             bytea NULL,
  context_manifest       jsonb NOT NULL DEFAULT '[]'::jsonb,
  result                 jsonb NULL,
  created_at             timestamptz NOT NULL DEFAULT now(),
  finished_at            timestamptz NULL
);
CREATE INDEX ix_ai_runs_period ON ai_runs (period_id, created_at);
CREATE INDEX ix_ai_runs_user ON ai_runs (user_id, created_at);
CREATE INDEX ix_ai_runs_project ON ai_runs (project_id, created_at);
CREATE INDEX ix_ai_runs_reserved ON ai_runs (created_at) WHERE status IN ('RESERVED','RUNNING');

CREATE TABLE ai_provider_events (
  id            bigserial PRIMARY KEY,
  provider_code text NOT NULL,
  event_type    text NOT NULL,
  details       jsonb NOT NULL DEFAULT '{}'::jsonb,
  occurred_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE ai_processing_queue (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  operation       text NOT NULL,
  priority        text NOT NULL CHECK (priority IN ('P1','P2','P3')),
  subject_type    text NOT NULL,
  subject_id      uuid NOT NULL,
  project_id      uuid NULL REFERENCES projects(id),
  requested_by    uuid NOT NULL REFERENCES users(id),
  idempotency_key text NOT NULL UNIQUE,
  status          text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','RUNNING','DONE','FAILED','WAITING_FALLBACK','CANCELLED')),
  attempts        int NOT NULL DEFAULT 0,
  run_at          timestamptz NOT NULL DEFAULT now(),
  locked_until    timestamptz NULL,
  last_error      text NULL,
  run_id          uuid NULL REFERENCES ai_runs(id),
  created_at      timestamptz NOT NULL DEFAULT now(),
  finished_at     timestamptz NULL
);
CREATE INDEX ix_ai_queue_pending ON ai_processing_queue (priority, run_at) WHERE status = 'PENDING';

CREATE TABLE ai_cache (
  cache_key       bytea PRIMARY KEY,
  operation       text NOT NULL,
  model_id        text NOT NULL,
  result          jsonb NOT NULL,
  source_versions jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at      timestamptz NOT NULL DEFAULT now(),
  expires_at      timestamptz NULL,
  hits            int NOT NULL DEFAULT 0
);

CREATE TABLE ai_suggestions (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  run_id      uuid NOT NULL REFERENCES ai_runs(id),
  project_id  uuid NULL REFERENCES projects(id),
  target_type text NOT NULL CHECK (target_type IN ('TASK','REQUIREMENT','SPEC_VERSION','SPEC_SECTION','INVESTIGATION','CODE')),
  target_id   uuid NOT NULL,
  payload     jsonb NOT NULL,
  is_test     boolean NOT NULL DEFAULT false,
  status      text NOT NULL DEFAULT 'PROPOSED' CHECK (status IN ('PROPOSED','ACCEPTED','REJECTED')),
  decided_by  uuid NULL REFERENCES users(id),
  decided_at  timestamptz NULL,
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_ai_suggestions_target ON ai_suggestions (target_type, target_id);
