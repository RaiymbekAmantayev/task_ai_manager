-- Phase 11: change manager & technical approval manager

CREATE TABLE approvals (
  id                            uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id                    uuid NULL REFERENCES projects(id),
  change_id                     uuid NULL,
  action_type                   text NOT NULL,
  risk_level                    text NOT NULL CHECK (risk_level IN ('LOW','MEDIUM','HIGH','CRITICAL')),
  payload                       jsonb NOT NULL,
  payload_hash                  bytea NOT NULL,
  summary                       text NOT NULL,
  requested_by                  uuid NOT NULL REFERENCES users(id),
  required_approver_permission  text NOT NULL DEFAULT 'can_approve_changes',
  requires_independent_approver boolean NOT NULL DEFAULT false,
  status                        text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','APPROVED','REJECTED','EXPIRED','CONSUMED','INVALIDATED')),
  decided_by                    uuid NULL REFERENCES users(id),
  decided_at                    timestamptz NULL,
  decision_comment              text NULL,
  expires_at                    timestamptz NOT NULL,
  consumed_at                   timestamptz NULL,
  consumed_execution_id         uuid NULL,
  created_at                    timestamptz NOT NULL DEFAULT now(),
  CHECK (NOT requires_independent_approver OR decided_by IS NULL OR decided_by <> requested_by)
);
CREATE INDEX ix_approvals_status ON approvals (status, expires_at);

CREATE OR REPLACE FUNCTION approvals_guard() RETURNS trigger AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    RAISE EXCEPTION 'approvals cannot be deleted' USING ERRCODE = 'check_violation';
  END IF;
  IF NEW.payload IS DISTINCT FROM OLD.payload OR NEW.payload_hash IS DISTINCT FROM OLD.payload_hash
     OR NEW.action_type IS DISTINCT FROM OLD.action_type OR NEW.requested_by IS DISTINCT FROM OLD.requested_by THEN
    RAISE EXCEPTION 'approval payload is immutable' USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.status IN ('CONSUMED','REJECTED','EXPIRED','INVALIDATED') THEN
    RAISE EXCEPTION 'approval % is final (%)', OLD.id, OLD.status USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_approvals_guard BEFORE UPDATE OR DELETE ON approvals
  FOR EACH ROW EXECUTE FUNCTION approvals_guard();

CREATE TABLE changes (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  number               bigint NOT NULL UNIQUE,
  project_id           uuid NOT NULL REFERENCES projects(id),
  task_id              uuid NOT NULL,
  author_id            uuid NULL REFERENCES users(id),
  author_kind          text NOT NULL DEFAULT 'USER' CHECK (author_kind IN ('USER','AI','SYSTEM')),
  ai_run_id            uuid NULL,
  change_type          text NOT NULL CHECK (change_type IN ('CODE_CHANGE','DATABASE_CHANGE','API_CHANGE','CONFIGURATION_CHANGE','DEVOPS_CHANGE','DOCUMENTATION_CHANGE','REFACTOR')),
  description          text NOT NULL,
  reason               text NOT NULL DEFAULT '',
  before_refs          jsonb NOT NULL DEFAULT '[]'::jsonb,
  after_refs           jsonb NOT NULL DEFAULT '[]'::jsonb,
  diff                 text NOT NULL DEFAULT '',
  commit_sha           text NULL,
  approval_id          uuid NULL REFERENCES approvals(id),
  verification_results jsonb NOT NULL DEFAULT '{}'::jsonb,
  risk_level           text NOT NULL DEFAULT 'LOW' CHECK (risk_level IN ('LOW','MEDIUM','HIGH','CRITICAL')),
  status               text NOT NULL DEFAULT 'PROPOSED' CHECK (status IN ('PROPOSED','WAITING_APPROVAL','APPROVED','EXECUTING','COMPLETED','FAILED','PARTIALLY_COMPLETED','REVERTED','REJECTED')),
  created_at           timestamptz NOT NULL DEFAULT now(),
  updated_at           timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (project_id, task_id) REFERENCES tasks (project_id, id),
  CHECK (author_kind <> 'AI' OR ai_run_id IS NOT NULL)
);
CREATE TRIGGER trg_changes_updated BEFORE UPDATE ON changes FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX ix_changes_project ON changes (project_id, created_at DESC);
ALTER TABLE approvals ADD CONSTRAINT fk_approvals_change FOREIGN KEY (change_id) REFERENCES changes(id);

CREATE TABLE change_files (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  change_id  uuid NOT NULL REFERENCES changes(id),
  path       text NOT NULL,
  operation  text NOT NULL CHECK (operation IN ('ADD','MODIFY','DELETE','RENAME')),
  old_path   text NULL,
  before_sha text NULL,
  after_sha  text NULL
);

CREATE TABLE change_reports (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  change_id  uuid NOT NULL REFERENCES changes(id),
  kind       text NOT NULL CHECK (kind IN ('EXECUTION','VERIFICATION','ROLLBACK')),
  content    jsonb NOT NULL,
  created_by uuid NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE tool_executions (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  approval_id     uuid NULL REFERENCES approvals(id),
  change_id       uuid NULL REFERENCES changes(id),
  command_id      text NOT NULL,
  args            jsonb NOT NULL DEFAULT '{}'::jsonb,
  requested_by    uuid NOT NULL REFERENCES users(id),
  started_at      timestamptz NOT NULL DEFAULT now(),
  finished_at     timestamptz NULL,
  exit_code       int NULL,
  stdout_redacted text NOT NULL DEFAULT '',
  stderr_redacted text NOT NULL DEFAULT '',
  status          text NOT NULL DEFAULT 'RUNNING' CHECK (status IN ('RUNNING','SUCCEEDED','FAILED','TIMEOUT','DENIED'))
);
