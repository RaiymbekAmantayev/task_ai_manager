-- OWNER's decision: the department roles get the rights of a «Финансист». They still see only their own
-- tasks. The four roles become editable in the dashboard, like the roles the OWNER adds.
CREATE TEMP TABLE new_rights ON COMMIT DROP AS
SELECT r.role, p.code FROM unnest(ARRAY['SALES','MENTOR_LEAD','ACADEMIC','MARKETER']) AS r(role)
CROSS JOIN unnest(ARRAY['can_create_investigation','can_create_tasks','can_edit_tasks','can_generate_specs',
  'can_prepare_changes','can_request_code_changes','can_use_ai','can_view_code','can_view_investigation',
  'can_view_project','can_view_repository','can_view_tasks']) AS p(code);

UPDATE roles SET builtin = false WHERE code IN ('SALES','MENTOR_LEAD','ACADEMIC','MARKETER');
INSERT INTO role_permission_templates (role, permission_code) SELECT role, code FROM new_rights ON CONFLICT DO NOTHING;

-- People who already have these roles, and links that are not used yet: both keep a copy of the rights.
INSERT INTO user_permissions (user_id, permission_code)
SELECT u.id, n.code FROM users u JOIN new_rights n ON n.role = u.role ON CONFLICT DO NOTHING;
INSERT INTO project_permissions (project_id, user_id, permission_code, granted_by)
SELECT m.project_id, m.user_id, n.code, m.added_by FROM project_members m JOIN new_rights n ON n.role = m.project_role
WHERE m.removed_at IS NULL ON CONFLICT DO NOTHING;
UPDATE user_invitations i SET global_permissions = ARRAY(
  SELECT unnest(i.global_permissions) UNION SELECT code FROM new_rights n WHERE n.role = i.role)
WHERE i.redeemed_at IS NULL AND i.revoked_at IS NULL AND i.role IN (SELECT role FROM new_rights);
