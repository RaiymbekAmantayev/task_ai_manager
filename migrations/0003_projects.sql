-- Phase 3: projects, members, settings, secrets, repositories

CREATE TABLE projects (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  key         text NOT NULL UNIQUE CHECK (key ~ '^[A-Z][A-Z0-9]{1,9}$'),
  name        text NOT NULL,
  description text NOT NULL DEFAULT '',
  tech_stack  text[] NOT NULL DEFAULT '{}',
  environment text NOT NULL DEFAULT 'PRODUCTION' CHECK (environment IN ('DEV','STAGING','PRODUCTION','MIXED')),
  status      text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','ARCHIVED')),
  created_by  uuid NOT NULL REFERENCES users(id),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  archived_at timestamptz NULL
);
CREATE TRIGGER trg_projects_updated BEFORE UPDATE ON projects FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE project_settings (
  project_id               uuid PRIMARY KEY REFERENCES projects(id),
  default_execution_policy text NOT NULL DEFAULT 'SELF_SERVICE'
                           CHECK (default_execution_policy IN ('SELF_SERVICE','AI_PREPARE','AI_EXECUTE','BLOCKED')),
  spec_required_task_types text[] NOT NULL DEFAULT '{BUG,FEATURE,IMPROVEMENT}',
  ai_enabled               boolean NOT NULL DEFAULT false,
  settings                 jsonb NOT NULL DEFAULT '{}'::jsonb,
  version                  int NOT NULL DEFAULT 1,
  updated_by               uuid NULL REFERENCES users(id),
  updated_at               timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE project_execution_policies (
  project_id  uuid NOT NULL REFERENCES projects(id),
  action_type text NOT NULL,
  policy      text NOT NULL CHECK (policy IN ('SELF_SERVICE','AI_PREPARE','AI_EXECUTE','BLOCKED')),
  updated_by  uuid NOT NULL REFERENCES users(id),
  updated_at  timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, action_type)
);

CREATE TABLE project_counters (
  project_id           uuid NOT NULL REFERENCES projects(id),
  counter              text NOT NULL,
  next_value           bigint NOT NULL DEFAULT 1,
  PRIMARY KEY (project_id, counter)
);

CREATE TABLE global_counters (
  counter    text PRIMARY KEY,
  next_value bigint NOT NULL DEFAULT 1
);

CREATE TABLE project_members (
  project_id   uuid NOT NULL REFERENCES projects(id),
  user_id      uuid NOT NULL REFERENCES users(id),
  project_role text NOT NULL CHECK (project_role IN ('ADMIN','DEVELOPER','REPORTER','VIEWER')),
  added_by     uuid NOT NULL REFERENCES users(id),
  added_at     timestamptz NOT NULL DEFAULT now(),
  removed_at   timestamptz NULL,
  PRIMARY KEY (project_id, user_id)
);

CREATE TABLE project_permissions (
  project_id      uuid NOT NULL,
  user_id         uuid NOT NULL,
  permission_code text NOT NULL REFERENCES permissions(code),
  granted_by      uuid NOT NULL REFERENCES users(id),
  granted_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (project_id, user_id, permission_code),
  FOREIGN KEY (project_id, user_id) REFERENCES project_members (project_id, user_id)
);

CREATE TABLE servers (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id   uuid NULL REFERENCES projects(id),
  name         text NOT NULL,
  host         text NOT NULL,
  environment  text NOT NULL DEFAULT 'PRODUCTION',
  kind         text NOT NULL DEFAULT 'PERSONAL_VPS' CHECK (kind IN ('PERSONAL_VPS','OTHER')),
  is_corporate boolean NOT NULL DEFAULT false,
  notes        text NOT NULL DEFAULT '',
  created_by   uuid NOT NULL REFERENCES users(id),
  created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE secrets (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  owner_kind text NOT NULL CHECK (owner_kind IN ('REPOSITORY','EXTERNAL_CONNECTION','AI_PROVIDER')),
  name       text NOT NULL,
  ciphertext bytea NOT NULL,
  nonce      bytea NOT NULL,
  key_id     text NOT NULL,
  created_by uuid NULL REFERENCES users(id),
  created_at timestamptz NOT NULL DEFAULT now(),
  rotated_at timestamptz NULL
);

CREATE TABLE repositories (
  id               uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id       uuid NOT NULL REFERENCES projects(id),
  provider         text NOT NULL DEFAULT 'GENERIC_GIT' CHECK (provider IN ('GITHUB','GITLAB','BITBUCKET','GENERIC_GIT','LOCAL')),
  url              text NOT NULL,
  default_branch   text NOT NULL DEFAULT 'main',
  credential_id    uuid NULL REFERENCES secrets(id),
  local_path       text NULL,
  status           text NOT NULL DEFAULT 'CONNECTED' CHECK (status IN ('CONNECTED','ERROR','DISABLED')),
  last_error       text NULL,
  last_fetched_at  timestamptz NULL,
  last_scanned_sha text NULL,
  created_by       uuid NOT NULL REFERENCES users(id),
  created_at       timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, url)
);
