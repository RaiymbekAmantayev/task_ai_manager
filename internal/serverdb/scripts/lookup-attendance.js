const SUBMISSION = `SELECT s.group_id, s.group_name, s.branch, s.lesson_date, t.full_name teacher, s.status, s.last_error,
  s.attempts, s.revision, s.created_at, s.updated_at FROM submissions s LEFT JOIN teachers t ON t.id = s.teacher_id`;

async function lookup(select, phones, names, raw) {
  const out = {};
  for (const name of names) {
    const words = name.split(/\s+/).slice(0, 3);
    const all = column => words.map(() => `${column} LIKE ?`).join(' AND ');
    const params = words.map(like);

    const teachers = await select(`SELECT id, full_name, branch, role, lang, active, hollihop_id,
      telegram_id IS NOT NULL telegram_linked FROM teachers WHERE ${all('full_name')} LIMIT 3`, params);
    if (teachers.length) {
      const ids = teachers.map(t => t.id);
      out['Преподаватели: ' + name] = teachers;
      out['Отметки преподавателя ' + name] = await select(`${SUBMISSION} WHERE s.teacher_id IN (?) ORDER BY s.lesson_date DESC, s.id DESC LIMIT 15`, [ids]);
      out['Замены преподавателя ' + name] = await select(
        'SELECT group_id, lesson_date, substitute_id, replaced_hh_id FROM substitutions WHERE substitute_id IN (?) ORDER BY lesson_date DESC LIMIT 10', [ids]);
      out['Запросы на исправление ' + name] = await select(
        'SELECT group_name, lesson_date, reason, status, admin_note, created_at, decided_at FROM edit_requests WHERE teacher_id IN (?) ORDER BY id DESC LIMIT 10', [ids]);
    }

    // A student: only the student's own line of each mark, not the whole group.
    const payload = 'CONVERT(CAST(s.payload AS CHAR) USING utf8mb4) COLLATE utf8mb4_unicode_ci';
    const marks = await raw(`SELECT s.group_name, s.lesson_date, s.status, s.last_error, CAST(s.payload AS CHAR) payload
      FROM submissions s WHERE ${all(payload)} ORDER BY s.lesson_date DESC LIMIT 15`, params);
    const found = [];
    for (const m of marks) {
      const students = JSON.parse(m.payload).students || [];
      for (const st of students) {
        if (words.every(w => String(st.name || '').toLowerCase().includes(w.toLowerCase())))
          found.push({ group_name: m.group_name, lesson_date: m.lesson_date, status: m.status, last_error: m.last_error, mark: JSON.stringify(st) });
      }
    }
    if (found.length) out['Отметки ученика ' + name] = clean(found);
    out['Пропуски и обратная связь ' + name] = await select(
      `SELECT student_id, student_name, group_names, lessons, period_from, period_to, status, reason, mentor, feedback_at FROM absence_feedback WHERE ${all('student_name')} ORDER BY period_to DESC LIMIT 5`, params);
    out['Удалить вручную в HollyHop ' + name] = await select(
      `SELECT student_name, group_name, lesson_date, kind, status, created_at FROM hh_cleanup WHERE ${all('student_name')} ORDER BY id DESC LIMIT 5`, params);
  }
  out['Отметки, не дошедшие до HollyHop'] = await select(`${SUBMISSION} WHERE s.status <> 'done' ORDER BY s.lesson_date DESC, s.id DESC LIMIT 10`);
  out['Запросы на исправление, ждущие решения'] = await select(
    "SELECT group_name, lesson_date, reason, created_at FROM edit_requests WHERE status = 'pending' ORDER BY id DESC LIMIT 5");
  return out;
}
