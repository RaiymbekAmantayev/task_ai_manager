-- Phase 7: customer approval (separate from technical approvals)

-- Shared immutable evidence store (investigations + customer approval attachments)
CREATE TABLE evidence (
  id                    uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id            uuid NOT NULL REFERENCES projects(id),
  owner_kind            text NOT NULL CHECK (owner_kind IN ('INVESTIGATION','CUSTOMER_APPROVAL','TASK')),
  owner_id              uuid NOT NULL,
  data_source_id        uuid NULL,
  kind                  text NOT NULL CHECK (kind IN ('API_RESPONSE','LOG_FILE','SCREENSHOT','DOCUMENT','NOTE')),
  request_method        text NULL,
  request_url_sanitized text NULL,
  response_status       int NULL,
  collected_at          timestamptz NOT NULL DEFAULT now(),
  content_type          text NOT NULL DEFAULT 'application/json',
  file_name             text NULL,
  content               bytea NOT NULL,
  sha256                bytea NOT NULL,
  redactions            jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_by            uuid NULL REFERENCES users(id)
);
CREATE INDEX ix_evidence_owner ON evidence (owner_kind, owner_id);
CREATE TRIGGER trg_evidence_append_only BEFORE UPDATE OR DELETE ON evidence
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE customer_approvals (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id           uuid NOT NULL REFERENCES projects(id),
  spec_id              uuid NOT NULL REFERENCES feature_specs(id),
  spec_version_id      uuid NOT NULL REFERENCES spec_versions(id),
  customer_id          uuid NOT NULL REFERENCES customers(id),
  contact_id           uuid NOT NULL REFERENCES customer_contacts(id),
  channel              text NOT NULL CHECK (channel IN ('CUSTOMER_LINK','TELEGRAM','DASHBOARD_USER','RECORDED_EXTERNAL')),
  document_hash        bytea NOT NULL,
  review_token_hash    bytea NULL UNIQUE,
  token_expires_at     timestamptz NULL,
  verification_level   text NOT NULL DEFAULT 'LINK_ONLY' CHECK (verification_level IN ('LINK_ONLY','LINK_AND_CODE','TELEGRAM_ID','ACCOUNT','EXTERNAL_DOCUMENT')),
  status               text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','APPROVED','CHANGES_REQUESTED','REJECTED','EXPIRED','CANCELLED','SUPERSEDED')),
  submitted_by         uuid NOT NULL REFERENCES users(id),
  submitted_at         timestamptz NOT NULL DEFAULT now(),
  decided_at           timestamptz NULL,
  approver_contact_id  uuid NULL REFERENCES customer_contacts(id),
  approver_user_id     uuid NULL REFERENCES users(id),
  decision_comment     text NULL,
  customer_remarks     jsonb NULL,
  decision_ip          text NULL,
  decision_user_agent  text NULL,
  external_evidence_id uuid NULL REFERENCES evidence(id),
  audit_log_id         bigint NULL,
  CHECK (channel <> 'RECORDED_EXTERNAL' OR status = 'PENDING' OR external_evidence_id IS NOT NULL)
);
CREATE UNIQUE INDEX ux_customer_approvals_pending ON customer_approvals (spec_version_id, contact_id) WHERE status = 'PENDING';

CREATE OR REPLACE FUNCTION customer_approvals_guard() RETURNS trigger AS $$
BEGIN
  IF TG_OP = 'DELETE' THEN
    RAISE EXCEPTION 'customer approvals cannot be deleted' USING ERRCODE = 'check_violation';
  END IF;
  IF NEW.document_hash IS DISTINCT FROM OLD.document_hash OR NEW.spec_version_id IS DISTINCT FROM OLD.spec_version_id
     OR NEW.contact_id IS DISTINCT FROM OLD.contact_id THEN
    RAISE EXCEPTION 'customer approval identity is immutable' USING ERRCODE = 'check_violation';
  END IF;
  IF OLD.status IN ('APPROVED','CHANGES_REQUESTED','REJECTED') THEN
    -- the only allowed change after a decision: APPROVED -> SUPERSEDED when a newer version is approved
    IF NOT (OLD.status = 'APPROVED' AND NEW.status = 'SUPERSEDED'
            AND NEW.decided_at IS NOT DISTINCT FROM OLD.decided_at
            AND NEW.decision_comment IS NOT DISTINCT FROM OLD.decision_comment) THEN
      RAISE EXCEPTION 'decided customer approval % is immutable', OLD.id USING ERRCODE = 'check_violation';
    END IF;
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_customer_approvals_guard BEFORE UPDATE OR DELETE ON customer_approvals
  FOR EACH ROW EXECUTE FUNCTION customer_approvals_guard();

CREATE TABLE customer_approval_events (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  customer_approval_id uuid NOT NULL REFERENCES customer_approvals(id),
  event_type           text NOT NULL CHECK (event_type IN ('SUBMITTED','NOTIFIED','VIEWED','CODE_SENT','CODE_VERIFIED','APPROVED','CHANGES_REQUESTED','REJECTED','EXPIRED','CANCELLED','REMINDER_SENT','SUPERSEDED')),
  actor_kind           text NOT NULL CHECK (actor_kind IN ('USER','CONTACT','SYSTEM')),
  actor_id             uuid NULL,
  channel              text NOT NULL,
  occurred_at          timestamptz NOT NULL DEFAULT now(),
  ip                   text NULL,
  user_agent           text NULL,
  details              jsonb NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX ix_customer_approval_events ON customer_approval_events (customer_approval_id, occurred_at);
CREATE TRIGGER trg_customer_approval_events_append_only BEFORE UPDATE OR DELETE ON customer_approval_events
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE review_codes (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  customer_approval_id uuid NOT NULL REFERENCES customer_approvals(id),
  code_hash            bytea NOT NULL,
  expires_at           timestamptz NOT NULL,
  attempts             int NOT NULL DEFAULT 0,
  verified_at          timestamptz NULL,
  created_at           timestamptz NOT NULL DEFAULT now()
);

-- Project knowledge (needed from Phase 7: approved specs are recorded here)
CREATE TABLE project_knowledge (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id          uuid NOT NULL REFERENCES projects(id),
  knowledge_type      text NOT NULL CHECK (knowledge_type IN ('ARCHITECTURE','BUSINESS_RULES','DATABASE','API','INTEGRATIONS','DEPLOYMENT','TECHNICAL_DECISIONS','KNOWN_ISSUES','TECHNICAL_DEBT','SPECIFICATIONS','INCIDENT_HISTORY','CHANGE_HISTORY')),
  title               text NOT NULL,
  content             text NOT NULL,
  source_type         text NULL,
  source_ref          text NULL,
  source_version      text NULL,
  confidence          text NOT NULL DEFAULT 'MEDIUM' CHECK (confidence IN ('HIGH','MEDIUM','LOW')),
  verification_status text NOT NULL DEFAULT 'UNVERIFIED' CHECK (verification_status IN ('UNVERIFIED','VERIFIED','OUTDATED')),
  ai_generated        boolean NOT NULL DEFAULT false,
  created_by          uuid NULL REFERENCES users(id),
  created_at          timestamptz NOT NULL DEFAULT now(),
  updated_at          timestamptz NOT NULL DEFAULT now(),
  search              tsvector GENERATED ALWAYS AS (
                        setweight(to_tsvector('russian', coalesce(title,'')), 'A') ||
                        setweight(to_tsvector('russian', coalesce(content,'')), 'B') ||
                        to_tsvector('english', coalesce(title,'') || ' ' || coalesce(content,''))
                      ) STORED
);
CREATE TRIGGER trg_project_knowledge_updated BEFORE UPDATE ON project_knowledge FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX ix_project_knowledge_search ON project_knowledge USING gin (search);
CREATE INDEX ix_project_knowledge_project ON project_knowledge (project_id, knowledge_type);
