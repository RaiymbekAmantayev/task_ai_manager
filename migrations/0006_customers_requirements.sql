-- Phase 6: customers & requirements

CREATE TABLE customers (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  name       text NOT NULL,
  kind       text NOT NULL DEFAULT 'COMPANY' CHECK (kind IN ('COMPANY','PERSON')),
  notes      text NOT NULL DEFAULT '',
  status     text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','ARCHIVED')),
  created_by uuid NOT NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE project_customers (
  project_id  uuid NOT NULL REFERENCES projects(id),
  customer_id uuid NOT NULL REFERENCES customers(id),
  PRIMARY KEY (project_id, customer_id)
);

CREATE TABLE customer_contacts (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  customer_id uuid NOT NULL REFERENCES customers(id),
  full_name   text NOT NULL,
  position    text NULL,
  email       citext NULL,
  phone       text NULL,
  telegram_id bigint NULL,
  user_id     uuid NULL REFERENCES users(id),
  status      text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','INACTIVE')),
  created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE customer_contact_approval_rights (
  contact_id uuid NOT NULL REFERENCES customer_contacts(id),
  project_id uuid NOT NULL REFERENCES projects(id),
  granted_by uuid NOT NULL REFERENCES users(id),
  granted_at timestamptz NOT NULL DEFAULT now(),
  revoked_at timestamptz NULL,
  PRIMARY KEY (contact_id, project_id)
);

CREATE TABLE customer_requests (
  id                uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id        uuid NOT NULL REFERENCES projects(id),
  number            bigint NOT NULL,
  customer_id       uuid NULL REFERENCES customers(id),
  contact_id        uuid NULL REFERENCES customer_contacts(id),
  request_type      text NOT NULL CHECK (request_type IN ('BUG','FEATURE','IMPROVEMENT','GENERAL')),
  title             text NOT NULL,
  description       text NOT NULL DEFAULT '',
  expected_result   text NULL,
  actual_result     text NULL,
  business_priority text NULL CHECK (business_priority IN ('LOW','MEDIUM','HIGH','CRITICAL')),
  source_channel    text NOT NULL DEFAULT 'WEB',
  related_objects   jsonb NOT NULL DEFAULT '[]'::jsonb,
  status            text NOT NULL DEFAULT 'NEW' CHECK (status IN ('NEW','ANALYZING','CLARIFICATION','CONVERTED','DUPLICATE','REJECTED')),
  duplicate_of      uuid NULL REFERENCES customer_requests(id),
  analysis          jsonb NULL,
  idempotency_key   text NULL,
  created_by        uuid NOT NULL REFERENCES users(id),
  created_at        timestamptz NOT NULL DEFAULT now(),
  search            tsvector GENERATED ALWAYS AS (
                      setweight(to_tsvector('russian', coalesce(title,'')), 'A') ||
                      setweight(to_tsvector('russian', coalesce(description,'')), 'B')
                    ) STORED,
  UNIQUE (project_id, number),
  UNIQUE (project_id, idempotency_key)
);
CREATE INDEX ix_customer_requests_search ON customer_requests USING gin (search);

ALTER TABLE tasks ADD CONSTRAINT fk_tasks_customer_request FOREIGN KEY (customer_request_id) REFERENCES customer_requests(id);

CREATE TABLE requirements (
  id                    uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id            uuid NOT NULL REFERENCES projects(id),
  request_id            uuid NOT NULL REFERENCES customer_requests(id),
  code                  text NOT NULL,
  statement             text NOT NULL,
  kind                  text NOT NULL DEFAULT 'FUNCTIONAL' CHECK (kind IN ('FUNCTIONAL','NON_FUNCTIONAL','BUSINESS_RULE','CONSTRAINT')),
  status                text NOT NULL DEFAULT 'DRAFT' CHECK (status IN ('DRAFT','NEEDS_CLARIFICATION','CONFIRMED','CONFLICT','OBSOLETE')),
  is_assumption         boolean NOT NULL DEFAULT false,
  confirmed_by_customer boolean NOT NULL DEFAULT false,
  version               int NOT NULL DEFAULT 1,
  created_by            uuid NOT NULL REFERENCES users(id),
  created_at            timestamptz NOT NULL DEFAULT now(),
  updated_at            timestamptz NOT NULL DEFAULT now(),
  UNIQUE (request_id, code)
);
CREATE TRIGGER trg_requirements_updated BEFORE UPDATE ON requirements FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE requirement_history (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  requirement_id uuid NOT NULL REFERENCES requirements(id),
  version        int NOT NULL,
  statement      text NOT NULL,
  status         text NOT NULL,
  changed_by     uuid NOT NULL REFERENCES users(id),
  changed_at     timestamptz NOT NULL DEFAULT now(),
  reason         text NULL
);
CREATE TRIGGER trg_requirement_history_append_only BEFORE UPDATE OR DELETE ON requirement_history
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE requirement_clarifications (
  id                      uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id              uuid NOT NULL REFERENCES projects(id),
  request_id              uuid NOT NULL REFERENCES customer_requests(id),
  requirement_id          uuid NULL REFERENCES requirements(id),
  question                text NOT NULL,
  asked_by                uuid NOT NULL REFERENCES users(id),
  addressed_to_contact_id uuid NULL REFERENCES customer_contacts(id),
  status                  text NOT NULL DEFAULT 'OPEN' CHECK (status IN ('OPEN','ANSWERED','CANCELLED')),
  created_at              timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE requirement_answers (
  id                     uuid PRIMARY KEY DEFAULT uuidv7(),
  clarification_id       uuid NOT NULL REFERENCES requirement_clarifications(id),
  answer                 text NOT NULL,
  answered_by_user_id    uuid NULL REFERENCES users(id),
  answered_by_contact_id uuid NULL REFERENCES customer_contacts(id),
  channel                text NOT NULL DEFAULT 'WEB',
  answered_at            timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER trg_requirement_answers_append_only BEFORE UPDATE OR DELETE ON requirement_answers
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();
