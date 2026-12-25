-- Phase 12: project intelligence (repository scanning)

CREATE TABLE repository_scans (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  repository_id uuid NOT NULL REFERENCES repositories(id),
  project_id    uuid NOT NULL REFERENCES projects(id),
  commit_sha    text NULL,
  base_sha      text NULL,
  mode          text NOT NULL CHECK (mode IN ('FULL','INCREMENTAL')),
  status        text NOT NULL DEFAULT 'QUEUED' CHECK (status IN ('QUEUED','RUNNING','SUCCEEDED','PARTIAL','FAILED')),
  started_at    timestamptz NULL,
  finished_at   timestamptz NULL,
  summary       jsonb NOT NULL DEFAULT '{}'::jsonb,
  errors        jsonb NOT NULL DEFAULT '[]'::jsonb,
  created_by    uuid NULL REFERENCES users(id),
  created_at    timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE scanned_files (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  repository_id   uuid NOT NULL REFERENCES repositories(id),
  scan_id         uuid NOT NULL REFERENCES repository_scans(id),
  path            text NOT NULL,
  language        text NULL,
  size_bytes      bigint NOT NULL DEFAULT 0,
  category        text NOT NULL CHECK (category IN ('SOURCE','CONFIG','MIGRATION','SCHEMA','DOC','TEST','MANIFEST','EXCLUDED_SECRET','OTHER')),
  excluded_reason text NULL,
  UNIQUE (repository_id, path)
);

CREATE TABLE code_symbols (
  id            uuid PRIMARY KEY DEFAULT uuidv7(),
  repository_id uuid NOT NULL REFERENCES repositories(id),
  file_path     text NOT NULL,
  kind          text NOT NULL CHECK (kind IN ('FUNCTION','METHOD','TYPE','ROUTE','MODEL','MIGRATION','JOB','CONTROLLER','SERVICE','INTEGRATION')),
  name          text NOT NULL,
  signature     text NOT NULL DEFAULT '',
  line_start    int NOT NULL DEFAULT 0,
  line_end      int NOT NULL DEFAULT 0,
  metadata      jsonb NOT NULL DEFAULT '{}'::jsonb,
  commit_sha    text NULL
);
CREATE INDEX ix_code_symbols_repo_kind ON code_symbols (repository_id, kind);
CREATE INDEX ix_code_symbols_file ON code_symbols (repository_id, file_path);
CREATE INDEX ix_code_symbols_name_trgm ON code_symbols USING gin (name gin_trgm_ops);
