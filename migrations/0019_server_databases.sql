-- Read-only access to the databases of the company's servers, used when the bot investigates a case.
ALTER TABLE secrets DROP CONSTRAINT secrets_owner_kind_check;
ALTER TABLE secrets ADD CONSTRAINT secrets_owner_kind_check
  CHECK (owner_kind IN ('REPOSITORY','EXTERNAL_CONNECTION','AI_PROVIDER','SERVER_DB'));

CREATE TABLE server_databases (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  project_id uuid NOT NULL REFERENCES projects(id),
  kind       text NOT NULL CHECK (kind IN ('ltcbot','attendance')),
  host       text NOT NULL,
  port       int  NOT NULL DEFAULT 22,
  secret_id  uuid NOT NULL REFERENCES secrets(id),
  public_key text NOT NULL,
  host_key   text NULL, -- pinned on first connect
  created_at timestamptz NOT NULL DEFAULT now(),
  UNIQUE (project_id, kind)
);
