CREATE USER IF NOT EXISTS 'pam_ro'@'%' IDENTIFIED BY '$PASS';
ALTER USER 'pam_ro'@'%' IDENTIFIED BY '$PASS';
REVOKE ALL PRIVILEGES, GRANT OPTION FROM 'pam_ro'@'%';
GRANT SELECT (id, full_name, branch, role, lang, active, hollihop_id, telegram_id) ON ltc_attendance.teachers TO 'pam_ro'@'%';
GRANT SELECT (id, teacher_id, group_id, group_name, branch, lesson_date, payload, status, last_error, attempts, revision, created_at, updated_at) ON ltc_attendance.submissions TO 'pam_ro'@'%';
GRANT SELECT (group_id, lesson_date, substitute_id, replaced_hh_id) ON ltc_attendance.substitutions TO 'pam_ro'@'%';
GRANT SELECT (id, teacher_id, group_name, lesson_date, reason, status, admin_note, created_at, decided_at) ON ltc_attendance.edit_requests TO 'pam_ro'@'%';
GRANT SELECT (student_id, student_name, group_names, lessons, period_from, period_to, status, reason, mentor, feedback_at) ON ltc_attendance.absence_feedback TO 'pam_ro'@'%';
GRANT SELECT (id, student_name, group_name, lesson_date, kind, status, created_at) ON ltc_attendance.hh_cleanup TO 'pam_ro'@'%';
