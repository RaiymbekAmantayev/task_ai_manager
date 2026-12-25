-- Phase 4: tasks

CREATE TABLE emergency_authorizations (
  id                    uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id            uuid NOT NULL REFERENCES projects(id),
  task_id               uuid NOT NULL,
  incident_reference    text NOT NULL,
  justification         text NOT NULL,
  authorized_by         uuid NOT NULL REFERENCES users(id),
  authorized_at         timestamptz NOT NULL DEFAULT now(),
  expires_at            timestamptz NOT NULL,
  post_incident_spec_id uuid NULL,
  status                text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','CLOSED_COMPLIANT','OVERDUE'))
);

CREATE TABLE tasks (
  id                         uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id                 uuid NOT NULL REFERENCES projects(id),
  number                     bigint NOT NULL,
  title                      text NOT NULL CHECK (length(title) BETWEEN 1 AND 300),
  description                text NOT NULL DEFAULT '',
  type                       text NOT NULL CHECK (type IN ('BUG','FEATURE','IMPROVEMENT','TECHNICAL_DEBT','REFACTOR','DEVOPS','INVESTIGATION','DOCUMENTATION','MAINTENANCE')),
  priority                   text NOT NULL DEFAULT 'P3' CHECK (priority IN ('P1','P2','P3','P4')),
  status                     text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','BACKLOG','READY','IN_PROGRESS','WAITING_FOR_USER','AI_REVIEW','HUMAN_REVIEW','BLOCKED','DONE','CANCELLED')),
  status_before_block        text NULL,
  creator_id                 uuid NOT NULL REFERENCES users(id),
  assignee_id                uuid NULL REFERENCES users(id),
  execution_mode             text NOT NULL DEFAULT 'SELF_SERVICE' CHECK (execution_mode IN ('SELF_SERVICE','AI_PREPARE','AI_EXECUTE','BLOCKED')),
  parent_task_id             uuid NULL,
  specification_id           uuid NULL,
  investigation_id           uuid NULL,
  customer_request_id        uuid NULL,
  emergency_authorization_id uuid NULL REFERENCES emergency_authorizations(id),
  git_branch                 text NULL,
  commit_sha                 text NULL,
  pull_request_url           text NULL,
  idempotency_key            text NULL,
  source_channel             text NOT NULL DEFAULT 'WEB',
  version                    int NOT NULL DEFAULT 1,
  created_at                 timestamptz NOT NULL DEFAULT now(),
  updated_at                 timestamptz NOT NULL DEFAULT now(),
  closed_at                  timestamptz NULL,
  search                     tsvector GENERATED ALWAYS AS (
                               setweight(to_tsvector('russian', coalesce(title,'')), 'A') ||
                               setweight(to_tsvector('russian', coalesce(description,'')), 'B') ||
                               to_tsvector('english', coalesce(title,'') || ' ' || coalesce(description,''))
                             ) STORED,
  UNIQUE (project_id, number),
  UNIQUE (project_id, id),
  UNIQUE (project_id, idempotency_key),
  FOREIGN KEY (project_id, parent_task_id) REFERENCES tasks (project_id, id)
);
CREATE TRIGGER trg_tasks_updated BEFORE UPDATE ON tasks FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE INDEX ix_tasks_project_status ON tasks (project_id, status);
CREATE INDEX ix_tasks_assignee ON tasks (assignee_id, status);
CREATE INDEX ix_tasks_search ON tasks USING gin (search);

ALTER TABLE emergency_authorizations
  ADD CONSTRAINT fk_emergency_task FOREIGN KEY (task_id) REFERENCES tasks(id);

CREATE TABLE task_events (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  task_id     uuid NOT NULL REFERENCES tasks(id),
  project_id  uuid NOT NULL REFERENCES projects(id),
  event_type  text NOT NULL,
  actor_id    uuid NULL REFERENCES users(id),
  actor_kind  text NOT NULL DEFAULT 'USER',
  from_value  jsonb NULL,
  to_value    jsonb NULL,
  reason      text NULL,
  occurred_at timestamptz NOT NULL DEFAULT now(),
  request_id  text NULL
);
CREATE INDEX ix_task_events_task ON task_events (task_id, occurred_at);
CREATE TRIGGER trg_task_events_append_only BEFORE UPDATE OR DELETE ON task_events
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE task_comments (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  task_id    uuid NOT NULL REFERENCES tasks(id),
  author_id  uuid NOT NULL REFERENCES users(id),
  body       text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  edited_at  timestamptz NULL,
  deleted_at timestamptz NULL
);
CREATE INDEX ix_task_comments_task ON task_comments (task_id, created_at);

CREATE TABLE task_checklists (
  id       uuid PRIMARY KEY DEFAULT uuidv7(),
  task_id  uuid NOT NULL REFERENCES tasks(id),
  position int NOT NULL,
  text     text NOT NULL,
  is_done  boolean NOT NULL DEFAULT false,
  done_by  uuid NULL REFERENCES users(id),
  done_at  timestamptz NULL
);

CREATE TABLE task_dependencies (
  project_id         uuid NOT NULL,
  task_id            uuid NOT NULL,
  depends_on_task_id uuid NOT NULL,
  kind               text NOT NULL DEFAULT 'BLOCKS' CHECK (kind IN ('BLOCKS','RELATES')),
  PRIMARY KEY (task_id, depends_on_task_id),
  CHECK (task_id <> depends_on_task_id),
  FOREIGN KEY (project_id, task_id) REFERENCES tasks (project_id, id),
  FOREIGN KEY (project_id, depends_on_task_id) REFERENCES tasks (project_id, id)
);

CREATE TABLE task_attachments (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  task_id     uuid NOT NULL REFERENCES tasks(id),
  file_name   text NOT NULL,
  mime_type   text NOT NULL,
  size_bytes  bigint NOT NULL,
  content     bytea NOT NULL,
  sha256      bytea NOT NULL,
  uploaded_by uuid NOT NULL REFERENCES users(id),
  uploaded_at timestamptz NOT NULL DEFAULT now()
);
