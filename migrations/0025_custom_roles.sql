-- Roles become rows, so the OWNER can add new ones in the dashboard. A custom role is based on a built-in
-- one (its code starts with the base code), which decides whether a person sees only their own tasks.
CREATE TABLE roles (
  code        text PRIMARY KEY CHECK (code ~ '^[A-Z][A-Z0-9_]{1,40}$'),
  name        text NOT NULL CHECK (length(btrim(name)) BETWEEN 1 AND 60),
  base        text NOT NULL CHECK (base IN ('OWNER','ADMIN','DEVELOPER','REPORTER','VIEWER')),
  builtin     boolean NOT NULL DEFAULT false,
  archived_at timestamptz NULL,
  sort        int NOT NULL DEFAULT 100,
  created_by  uuid NULL REFERENCES users(id),
  created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ux_roles_name ON roles (lower(btrim(name))) WHERE archived_at IS NULL;

INSERT INTO roles (code, name, base, builtin, sort) VALUES
  ('OWNER','Владелец','OWNER',true,0),
  ('ADMIN','Администратор','ADMIN',true,1),
  ('DEVELOPER','Разработчик','DEVELOPER',true,2),
  ('SALES','ОП','REPORTER',true,3),
  ('MENTOR_LEAD','Рук. менторов','REPORTER',true,4),
  ('ACADEMIC','Учебка','REPORTER',true,5),
  ('MARKETER','Маркетолог','REPORTER',true,6),
  ('REPORTER','Автор обращений','REPORTER',true,7),
  ('VIEWER','Наблюдатель','VIEWER',true,8);

ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_fkey FOREIGN KEY (role) REFERENCES roles(code);
ALTER TABLE user_invitations DROP CONSTRAINT user_invitations_role_check;
ALTER TABLE user_invitations ADD CONSTRAINT user_invitations_role_check CHECK (role <> 'OWNER');
ALTER TABLE user_invitations ADD CONSTRAINT user_invitations_role_fkey FOREIGN KEY (role) REFERENCES roles(code);
ALTER TABLE project_members DROP CONSTRAINT project_members_project_role_check;
ALTER TABLE project_members ADD CONSTRAINT project_members_project_role_check CHECK (project_role <> 'OWNER');
ALTER TABLE project_members ADD CONSTRAINT project_members_project_role_fkey FOREIGN KEY (project_role) REFERENCES roles(code);
ALTER TABLE role_permission_templates ADD CONSTRAINT role_permission_templates_role_fkey FOREIGN KEY (role) REFERENCES roles(code);
