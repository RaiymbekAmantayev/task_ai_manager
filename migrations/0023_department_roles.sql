-- Roles named after the departments of the company. Their rights equal REPORTER: they file tasks and
-- see their own; the OWNER can grant more to a person.
ALTER TABLE users DROP CONSTRAINT users_role_check;
ALTER TABLE users ADD CONSTRAINT users_role_check
  CHECK (role IN ('OWNER','ADMIN','DEVELOPER','REPORTER','VIEWER','SALES','MENTOR_LEAD','ACADEMIC','MARKETER'));
ALTER TABLE user_invitations DROP CONSTRAINT user_invitations_role_check;
ALTER TABLE user_invitations ADD CONSTRAINT user_invitations_role_check
  CHECK (role IN ('ADMIN','DEVELOPER','REPORTER','VIEWER','SALES','MENTOR_LEAD','ACADEMIC','MARKETER'));
ALTER TABLE project_members DROP CONSTRAINT project_members_project_role_check;
ALTER TABLE project_members ADD CONSTRAINT project_members_project_role_check
  CHECK (project_role IN ('ADMIN','DEVELOPER','REPORTER','VIEWER','SALES','MENTOR_LEAD','ACADEMIC','MARKETER'));

INSERT INTO role_permission_templates (role, permission_code)
SELECT r.role, t.permission_code FROM role_permission_templates t
CROSS JOIN unnest(ARRAY['SALES','MENTOR_LEAD','ACADEMIC','MARKETER']) AS r(role)
WHERE t.role = 'REPORTER';
