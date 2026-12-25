-- Phase 2: users, permissions, sessions, audit

CREATE TABLE users (
  id                uuid PRIMARY KEY DEFAULT uuidv7(),
  telegram_id       bigint NULL UNIQUE,
  telegram_username text NULL,
  display_name      text NOT NULL,
  email             citext NULL UNIQUE,
  role              text NOT NULL CHECK (role IN ('OWNER','ADMIN','DEVELOPER','REPORTER','VIEWER')),
  status            text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','DEACTIVATED')),
  timezone          text NOT NULL DEFAULT 'Asia/Almaty',
  deactivated_at    timestamptz NULL,
  deactivated_by    uuid NULL,
  created_at        timestamptz NOT NULL DEFAULT now(),
  updated_at        timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER trg_users_updated BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX ux_users_single_owner ON users ((true)) WHERE role = 'OWNER' AND status = 'ACTIVE';

-- Telegram ID is an immutable external identifier once set (§6.3)
CREATE OR REPLACE FUNCTION users_telegram_immutable() RETURNS trigger AS $$
BEGIN
  IF OLD.telegram_id IS NOT NULL AND NEW.telegram_id IS DISTINCT FROM OLD.telegram_id THEN
    RAISE EXCEPTION 'telegram_id is immutable' USING ERRCODE = 'check_violation';
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
CREATE TRIGGER trg_users_telegram_immutable BEFORE UPDATE ON users
  FOR EACH ROW EXECUTE FUNCTION users_telegram_immutable();

CREATE TABLE permissions (
  code        text PRIMARY KEY,
  scope_kind  text NOT NULL CHECK (scope_kind IN ('GLOBAL','PROJECT','BOTH')),
  description text NOT NULL
);

INSERT INTO permissions (code, scope_kind, description) VALUES
  ('can_view_project','BOTH','Просмотр проекта'),
  ('can_view_tasks','BOTH','Просмотр задач'),
  ('can_create_tasks','BOTH','Создание задач'),
  ('can_edit_tasks','BOTH','Редактирование задач'),
  ('can_assign_tasks','BOTH','Назначение задач'),
  ('can_delete_tasks','BOTH','Удаление задач'),
  ('can_use_ai','BOTH','Использование AI'),
  ('can_generate_specs','BOTH','Подготовка ТЗ'),
  ('can_view_ai_usage','BOTH','Просмотр расходов AI'),
  ('can_view_repository','BOTH','Просмотр репозитория'),
  ('can_view_code','BOTH','Просмотр кода'),
  ('can_request_code_changes','BOTH','Запрос изменений кода'),
  ('can_prepare_changes','BOTH','Подготовка изменений'),
  ('can_create_investigation','BOTH','Создание расследований'),
  ('can_view_investigation','BOTH','Просмотр расследований'),
  ('can_manage_integrations','BOTH','Управление интеграциями'),
  ('can_submit_customer_approval','BOTH','Отправка ТЗ на согласование заказчику'),
  ('can_approve_customer_specification','BOTH','Утверждение ТЗ от имени заказчика (только контакт заказчика)'),
  ('can_approve_changes','BOTH','Технический approval'),
  ('can_execute_changes','BOTH','Выполнение изменений'),
  ('can_manage_users','GLOBAL','Управление пользователями'),
  ('can_manage_projects','BOTH','Управление проектами'),
  ('can_manage_ai_budget','GLOBAL','Управление AI-бюджетом'),
  ('can_manage_servers','GLOBAL','Управление серверами'),
  ('can_execute_devops','GLOBAL','Выполнение DevOps-команд');

CREATE TABLE role_permission_templates (
  role            text NOT NULL,
  permission_code text NOT NULL REFERENCES permissions(code),
  PRIMARY KEY (role, permission_code)
);

INSERT INTO role_permission_templates (role, permission_code)
SELECT 'ADMIN', unnest(ARRAY[
  'can_view_project','can_view_tasks','can_create_tasks','can_edit_tasks','can_assign_tasks','can_delete_tasks',
  'can_use_ai','can_generate_specs','can_view_ai_usage','can_view_repository','can_view_code',
  'can_request_code_changes','can_create_investigation','can_view_investigation',
  'can_submit_customer_approval','can_approve_changes','can_manage_users','can_manage_projects']);
INSERT INTO role_permission_templates (role, permission_code)
SELECT 'DEVELOPER', unnest(ARRAY[
  'can_view_project','can_view_tasks','can_create_tasks','can_edit_tasks','can_assign_tasks',
  'can_use_ai','can_generate_specs','can_view_repository','can_view_code','can_request_code_changes',
  'can_prepare_changes','can_create_investigation','can_view_investigation']);
INSERT INTO role_permission_templates (role, permission_code)
SELECT 'REPORTER', unnest(ARRAY['can_view_project','can_view_tasks','can_create_tasks']);
INSERT INTO role_permission_templates (role, permission_code)
SELECT 'VIEWER', unnest(ARRAY['can_view_project','can_view_tasks']);

CREATE TABLE user_permissions (
  user_id         uuid NOT NULL REFERENCES users(id),
  permission_code text NOT NULL REFERENCES permissions(code),
  granted_by      uuid NULL REFERENCES users(id),
  granted_at      timestamptz NOT NULL DEFAULT now(),
  PRIMARY KEY (user_id, permission_code)
);

CREATE TABLE user_invitations (
  id                   uuid PRIMARY KEY DEFAULT uuidv7(),
  token_hash           bytea NOT NULL UNIQUE,
  role                 text NOT NULL CHECK (role IN ('ADMIN','DEVELOPER','REPORTER','VIEWER')),
  display_name         text NULL,
  intended_telegram_id bigint NULL,
  project_grants       jsonb NOT NULL DEFAULT '[]'::jsonb,
  global_permissions   text[] NOT NULL DEFAULT '{}',
  created_by           uuid NOT NULL REFERENCES users(id),
  created_at           timestamptz NOT NULL DEFAULT now(),
  expires_at           timestamptz NOT NULL,
  redeemed_at          timestamptz NULL,
  redeemed_by          uuid NULL REFERENCES users(id),
  revoked_at           timestamptz NULL
);

CREATE TABLE user_sessions (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id      uuid NOT NULL REFERENCES users(id),
  token_hash   bytea NOT NULL UNIQUE,
  csrf_token   text NOT NULL,
  channel      text NOT NULL DEFAULT 'WEB',
  created_at   timestamptz NOT NULL DEFAULT now(),
  last_seen_at timestamptz NOT NULL DEFAULT now(),
  expires_at   timestamptz NOT NULL,
  revoked_at   timestamptz NULL,
  ip           text NULL,
  user_agent   text NULL
);
CREATE INDEX ix_user_sessions_user ON user_sessions (user_id);

CREATE TABLE login_codes (
  id           uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id      uuid NOT NULL REFERENCES users(id),
  kind         text NOT NULL DEFAULT 'CODE' CHECK (kind IN ('CODE','LINK')),
  code_hash    bytea NOT NULL,
  expires_at   timestamptz NOT NULL,
  attempts     int NOT NULL DEFAULT 0,
  consumed_at  timestamptz NULL,
  requested_ip text NULL,
  created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_login_codes_user ON login_codes (user_id, created_at DESC);

CREATE TABLE access_audit_logs (
  id              bigserial PRIMARY KEY,
  occurred_at     timestamptz NOT NULL DEFAULT now(),
  actor_user_id   uuid NULL,
  telegram_id     bigint NULL,
  channel         text NOT NULL,
  action          text NOT NULL,
  permission_code text NULL,
  project_id      uuid NULL,
  resource_type   text NULL,
  resource_id     text NULL,
  result          text NOT NULL CHECK (result IN ('DENIED','UNAUTHENTICATED','RATE_LIMITED')),
  ip              text NULL,
  user_agent      text NULL,
  request_id      text NULL
);
CREATE INDEX ix_access_audit_time ON access_audit_logs (occurred_at DESC);
CREATE TRIGGER trg_access_audit_append_only BEFORE UPDATE OR DELETE ON access_audit_logs
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();

CREATE TABLE audit_logs (
  id            bigserial PRIMARY KEY,
  occurred_at   timestamptz NOT NULL DEFAULT now(),
  actor_kind    text NOT NULL,
  actor_id      uuid NULL,
  channel       text NOT NULL,
  action        text NOT NULL,
  project_id    uuid NULL,
  resource_type text NULL,
  resource_id   text NULL,
  details       jsonb NOT NULL DEFAULT '{}'::jsonb,
  request_id    text NULL,
  ip            text NULL,
  prev_hash     bytea NULL,
  hash          bytea NOT NULL
);
CREATE INDEX ix_audit_logs_time ON audit_logs (occurred_at DESC);
CREATE INDEX ix_audit_logs_project ON audit_logs (project_id, occurred_at DESC);
CREATE TRIGGER trg_audit_append_only BEFORE UPDATE OR DELETE ON audit_logs
  FOR EACH ROW EXECUTE FUNCTION forbid_update_delete();
