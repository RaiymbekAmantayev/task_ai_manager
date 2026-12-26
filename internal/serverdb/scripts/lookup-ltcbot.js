async function lookup(select, phones, names) {
  const ids = new Set();
  for (const p of phones)
    for (const r of await select('SELECT DISTINCT student_client_id id FROM contacts WHERE phone_key = ? LIMIT 5', [p])) ids.add(r.id);
  if (!ids.size)
    for (const n of names) {
      const words = n.split(/\s+/).slice(0, 3);
      const where = words.map(() => "CONCAT_WS(' ', last_name, first_name, middle_name) LIKE ?").join(' AND ');
      for (const r of await select(`SELECT client_id id FROM students WHERE ${where} LIMIT 5`, words.map(like))) ids.add(r.id);
    }
  const out = {
    'Синхронизация с HolliHop': await select('SELECT k, v FROM sync_state LIMIT 20'),
  };
  const list = [...ids].slice(0, 5);
  if (!list.length) {
    out['Последние неотправленные отчёты родителям'] = await select(
      "SELECT student_client_id, lesson_date, group_name, status, error, created_at FROM lesson_reports WHERE status <> 'sent' ORDER BY created_at DESC LIMIT 15");
    out['Последние рассылки'] = await select(
      'SELECT id, status, audience, total, sent, failed, blocked, created_at, finished_at FROM broadcasts ORDER BY id DESC LIMIT 5');
    return out;
  }
  out['Ученики'] = await select(
    'SELECT client_id, hh_id, last_name, first_name, status, coins, call_status, call_day, hh_created, hh_updated, synced_at FROM students WHERE client_id IN (?)', [list]);
  out['Кто зарегистрирован в боте'] = await select(
    `SELECT l.student_client_id, l.relation, l.created_at registered_at, u.lang, u.is_subscribed, u.is_blocked, u.updated_at
     FROM tg_links l JOIN tg_users u ON u.id = l.tg_user_id WHERE l.student_client_id IN (?) LIMIT 20`, [list]);
  out['Отчёты после уроков'] = await select(
    'SELECT student_client_id, lesson_date, group_name, attendance, status, error, created_at, sent_at FROM lesson_reports WHERE student_client_id IN (?) ORDER BY created_at DESC LIMIT 15', [list]);
  out['Операции с коинами'] = await select(
    'SELECT student_client_id, created_at, action, employee_name, product_name, price, coins_before, coins_after, note FROM coin_log WHERE student_client_id IN (?) ORDER BY created_at DESC LIMIT 15', [list]);
  out['Рассылки этим ученикам'] = await select(
    'SELECT student_client_id, broadcast_id, status, error, sent_at FROM broadcast_recipients WHERE student_client_id IN (?) ORDER BY id DESC LIMIT 10', [list]);
  return out;
}
