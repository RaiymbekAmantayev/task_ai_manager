-- Phase 9: incident investigation, timeline, evidence links, findings, reports

CREATE TABLE external_systems (
  code           text PRIMARY KEY,
  name           text NOT NULL,
  connector_kind text NOT NULL,
  capabilities   jsonb NOT NULL DEFAULT '{}'::jsonb
);
INSERT INTO external_systems (code, name, connector_kind) VALUES
  ('AMOCRM', 'amoCRM', 'amocrm'),
  ('HH', 'HH.ru / HeadHunter', 'hh'),
  ('MOCK', 'Mock external system (tests/demo)', 'mock'),
  ('INTERNAL_BACKEND', 'Own backend logs', 'logs');

CREATE TABLE external_connections (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id           uuid NOT NULL REFERENCES projects(id),
  external_system_code text NOT NULL REFERENCES external_systems(code),
  name                 text NOT NULL,
  base_url             text NOT NULL DEFAULT '',
  auth_kind            text NOT NULL DEFAULT 'NONE' CHECK (auth_kind IN ('OAUTH2','API_TOKEN','NONE')),
  secret_id            uuid NULL REFERENCES secrets(id),
  scopes               text[] NOT NULL DEFAULT '{}',
  status               text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','NEEDS_REAUTH','DISABLED','ERROR')),
  settings             jsonb NOT NULL DEFAULT '{}'::jsonb,
  rate_limit_per_sec   numeric NOT NULL DEFAULT 5,
  last_health_at       timestamptz NULL,
  last_health_status   text NULL,
  created_by           uuid NOT NULL REFERENCES users(id),
  created_at           timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE external_connection_permissions (
  connection_id uuid NOT NULL REFERENCES external_connections(id),
  user_id       uuid NOT NULL REFERENCES users(id),
  permission    text NOT NULL CHECK (permission IN ('USE_IN_INVESTIGATION','MANAGE')),
  granted_by    uuid NOT NULL REFERENCES users(id),
  granted_at    timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (connection_id, user_id, permission)
);

CREATE TABLE api_quota_usage (
  connection_id uuid NOT NULL REFERENCES external_connections(id),
  window_start  timestamptz NOT NULL,
  requests      int NOT NULL DEFAULT 0,
  PRIMARY KEY (connection_id, window_start)
);

CREATE TABLE investigations (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  number               bigint NOT NULL UNIQUE,
  project_id           uuid NOT NULL REFERENCES projects(id),
  type                 text NOT NULL CHECK (type IN ('INCIDENT','BUG_INVESTIGATION','INTEGRATION_FAILURE','DATA_MISMATCH','WORKFLOW_FAILURE','USER_ACTION_REVIEW','API_FAILURE','HISTORICAL_CASE')),
  status               text NOT NULL DEFAULT 'CREATED' CHECK (status IN ('CREATED','WAITING_FOR_ACCESS','COLLECTING_DATA','DATA_COLLECTION_COMPLETED','ANALYZING','WAITING_FOR_ADDITIONAL_DATA','REPORT_READY','ROOT_CAUSE_CONFIRMED','ROOT_CAUSE_NOT_CONFIRMED','CLOSED','FAILED')),
  title                text NOT NULL,
  problem_description  text NOT NULL DEFAULT '',
  external_system_code text NULL REFERENCES external_systems(code),
  primary_object_type  text NULL,
  primary_object_id    text NULL,
  time_from            timestamptz NULL,
  time_to              timestamptz NULL,
  timezone             text NULL,
  responsible_user_ref text NULL,
  request_id           text NULL,
  correlation_id       text NULL,
  expected_behavior    text NULL,
  actual_behavior      text NULL,
  idempotency_key      text NULL,
  created_by           uuid NOT NULL REFERENCES users(id),
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  closed_at            timestamptz NULL,
  UNIQUE (project_id, id),
  UNIQUE (project_id, idempotency_key),
  CHECK (time_from IS NULL OR time_to IS NULL OR time_from <= time_to)
);
CREATE TRIGGER trg_investigations_updated BEFORE UPDATE ON investigations FOR EACH ROW EXECUTE FUNCTION set_updated_at();

ALTER TABLE tasks ADD CONSTRAINT fk_tasks_investigation_same_project
  FOREIGN KEY (project_id, investigation_id) REFERENCES investigations (project_id, id);

CREATE TABLE investigation_objects (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id     uuid NOT NULL REFERENCES investigations(id),
  external_system_code text NOT NULL,
  object_type          text NOT NULL,
  object_id            text NOT NULL,
  role                 text NOT NULL DEFAULT 'PRIMARY' CHECK (role IN ('PRIMARY','RELATED')),
  discovered_via       text NOT NULL DEFAULT 'USER' CHECK (discovered_via IN ('USER','CONNECTOR')),
  UNIQUE (investigation_id, external_system_code, object_type, object_id)
);

CREATE TABLE investigation_data_sources (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id uuid NOT NULL REFERENCES investigations(id),
  connection_id    uuid NULL REFERENCES external_connections(id),
  source_kind      text NOT NULL CHECK (source_kind IN ('CONNECTOR','LOG_UPLOAD','MANUAL','BACKEND_LOGS')),
  object_type      text NULL,
  object_id        text NULL,
  status           text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','COLLECTING','COMPLETED','PARTIAL','FAILED','NO_ACCESS')),
  requests_made    int NOT NULL DEFAULT 0,
  items_collected  int NOT NULL DEFAULT 0,
  started_at       timestamptz NULL,
  finished_at      timestamptz NULL,
  error            text NULL,
  missing_info     text[] NOT NULL DEFAULT '{}'
);

CREATE TABLE investigation_events (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id     uuid NOT NULL REFERENCES investigations(id),
  external_system_code text NOT NULL,
  source_event_id      text NULL,
  event_type           text NOT NULL,
  object_type          text NULL,
  object_id            text NULL,
  actor                text NULL,
  occurred_at          timestamptz NULL,
  sent_at              timestamptz NULL,
  received_at          timestamptz NULL,
  processed_at         timestamptz NULL,
  sort_at              timestamptz NOT NULL,
  sort_basis           text NOT NULL CHECK (sort_basis IN ('OCCURRED','SENT','RECEIVED','PROCESSED')),
  request_id           text NULL,
  correlation_id       text NULL,
  webhook_id           text NULL,
  source_reference     text NOT NULL DEFAULT '',
  evidence_id          uuid NOT NULL REFERENCES evidence(id),
  normalized_data      jsonb NOT NULL DEFAULT '{}'::jsonb,
  created_at           timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ux_investigation_events_source ON investigation_events (investigation_id, external_system_code, source_event_id)
  WHERE source_event_id IS NOT NULL;
CREATE INDEX ix_investigation_events_sort ON investigation_events (investigation_id, sort_at);
CREATE INDEX ix_investigation_events_req ON investigation_events (investigation_id, request_id);
CREATE INDEX ix_investigation_events_corr ON investigation_events (investigation_id, correlation_id);
CREATE TRIGGER trg_investigation_events_append_only BEFORE UPDATE OR DELETE ON investigation_events
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE investigation_event_links (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id uuid NOT NULL REFERENCES investigations(id),
  event_a_id       uuid NOT NULL REFERENCES investigation_events(id),
  event_b_id       uuid NOT NULL REFERENCES investigation_events(id),
  match_type       text NOT NULL CHECK (match_type IN ('REQUEST_ID','CORRELATION_ID','EXTERNAL_OBJECT_ID','INTERNAL_OBJECT_ID','WEBHOOK_ID','EVENT_ID','TIME_PROXIMITY')),
  match_value      text NULL,
  certainty        text NOT NULL CHECK (certainty IN ('EXACT','HYPOTHESIS')),
  time_delta_ms    bigint NULL,
  created_by_kind  text NOT NULL DEFAULT 'SYSTEM' CHECK (created_by_kind IN ('SYSTEM','USER','AI')),
  created_at       timestamptz NOT NULL DEFAULT now(),
  CHECK (match_type <> 'TIME_PROXIMITY' OR certainty = 'HYPOTHESIS'),
  CHECK (event_a_id <> event_b_id),
  UNIQUE (event_a_id, event_b_id, match_type)
);

CREATE TABLE investigation_findings (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id uuid NOT NULL REFERENCES investigations(id),
  classification   text NOT NULL CHECK (classification IN ('FACT','HYPOTHESIS','UNKNOWN')),
  category         text NOT NULL CHECK (category IN ('WHAT','WHEN','TRIGGER','SOURCE_SYSTEM','PROPAGATION','FAILURE_STAGE','EXECUTED_OPS','NOT_EXECUTED_OPS','DATA_CHANGED','DATA_UNCHANGED','ROOT_CAUSE','CONSEQUENCES','ERROR','MISSING_EVIDENCE','RECOMMENDATION')),
  statement        text NOT NULL,
  evidence_ids     uuid[] NOT NULL DEFAULT '{}',
  event_ids        uuid[] NOT NULL DEFAULT '{}',
  ai_generated     boolean NOT NULL DEFAULT false,
  created_by       uuid NULL REFERENCES users(id),
  created_kind     text NOT NULL DEFAULT 'USER' CHECK (created_kind IN ('USER','SYSTEM','AI')),
  created_at       timestamptz NOT NULL DEFAULT now(),
  superseded_by    uuid NULL REFERENCES investigation_findings(id),
  CHECK (classification <> 'FACT' OR cardinality(evidence_ids) > 0),
  CHECK (NOT ai_generated OR classification <> 'FACT')
);

CREATE TABLE investigation_hypotheses (
  id                        uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id          uuid NOT NULL REFERENCES investigations(id),
  statement                 text NOT NULL,
  is_root_cause_candidate   boolean NOT NULL DEFAULT false,
  status                    text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','CONFIRMED','REJECTED')),
  confirmed_by              uuid NULL REFERENCES users(id),
  confirmation_evidence_ids uuid[] NOT NULL DEFAULT '{}',
  ai_generated              boolean NOT NULL DEFAULT false,
  created_by                uuid NULL REFERENCES users(id),
  created_at                timestamptz NOT NULL DEFAULT now(),
  CHECK (status <> 'CONFIRMED' OR (confirmed_by IS NOT NULL AND cardinality(confirmation_evidence_ids) > 0))
);

CREATE TABLE investigation_reports (
  id                uuid PRIMARY KEY DEFAULT uuidv7(),
  investigation_id  uuid NOT NULL REFERENCES investigations(id),
  version           int NOT NULL,
  status            text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','FINAL')),
  content           jsonb NOT NULL,
  rendered_markdown text NOT NULL,
  content_hash      bytea NOT NULL,
  generated_by_kind text NOT NULL DEFAULT 'SYSTEM' CHECK (generated_by_kind IN ('SYSTEM','USER','AI_ASSISTED')),
  created_by        uuid NULL REFERENCES users(id),
  created_at        timestamptz NOT NULL DEFAULT now(),
  UNIQUE (investigation_id, version)
);

CREATE OR REPLACE FUNCTION investigation_reports_guard() RETURNS trigger AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    IF OLD.status = 'FINAL' THEN RAISE EXCEPTION 'final report is immutable' USING ERRCODE='check_violation'; END IF;
    RETURN OLD;
  END IF;
  IF OLD.status = 'FINAL' THEN
    RAISE EXCEPTION 'final report % is immutable', OLD.id USING ERRCODE = 'check_violation';
  END IF;
  IF NEW.content IS DISTINCT FROM OLD.content OR NEW.content_hash IS DISTINCT FROM OLD.content_hash THEN
    RAISE EXCEPTION 'report content is immutable; create a new version' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_investigation_reports_guard BEFORE UPDATE OR DELETE ON investigation_reports
  FOR EACH ROW EXECUTE FUNCTION investigation_reports_guard();

CREATE TABLE investigation_related_tasks (
  investigation_id uuid NOT NULL REFERENCES investigations(id),
  task_id          uuid NOT NULL REFERENCES tasks(id),
  finding_id       uuid NULL REFERENCES investigation_findings(id),
  relation         text NOT NULL DEFAULT 'FIX' CHECK (relation IN ('FIX','IMPROVEMENT','FEATURE','FOLLOW_UP')),
  created_at       timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (investigation_id, task_id)
);
CREATE UNIQUE INDEX ux_investigation_related_finding ON investigation_related_tasks (investigation_id, finding_id)
  WHERE finding_id IS NOT NULL;
