// Read-only lookup, started by sshd as the only command of the system's key. It takes
// {"phones":[...],"names":[...]} on stdin and prints JSON. Queries are fixed and parameterized;
// the database user can only SELECT the listed columns.
'use strict';
const fs = require('fs');
const mysql = require('/opt/pam-db/node_modules/mysql2/promise');

const hide = v => typeof v !== 'string' ? v : v
  .replace(/[\w.+-]+@[\w-]+\.[\w.]+/g, '[скрыто]')
  .replace(/(?<!\d)(\+?7|8)[\s\-()]*7\d{2}[\s\-()]*\d{3}[\s\-()]*\d{2}[\s\-()]*\d{2}(?!\d)/g, '[скрыто]')
  .replace(/(?<!\d)\d{12}(?!\d)/g, '[скрыто]')
  .slice(0, 300);
const clean = rows => rows.map(r => Object.fromEntries(Object.entries(r)
  .filter(([, v]) => v !== null && v !== '')
  .map(([k, v]) => [k, hide(v)])));
const like = s => '%' + s.replace(/[\\%_]/g, '\\$&') + '%';
const strings = (v, re) => (Array.isArray(v) ? v : []).filter(x => typeof x === 'string' && re.test(x)).slice(0, 3);

(async () => {
  let input = '';
  for await (const chunk of process.stdin) {
    input += chunk;
    if (input.length > 4000) throw new Error('input too long');
  }
  const q = JSON.parse(input || '{}');
  const phones = strings(q.phones, /^\d{10}$/);
  const names = strings(q.names, /^[\p{L} .'’-]{3,80}$/u);
  const db = await mysql.createConnection({ ...JSON.parse(fs.readFileSync('/home/pam-db/db.json', 'utf8')), dateStrings: true });
  try {
    await db.query('SET SESSION TRANSACTION READ ONLY');
    const raw = async (sql, params = []) => (await db.query(sql, params))[0];
    const select = async (sql, params = []) => clean(await raw(sql, params));
    process.stdout.write(JSON.stringify(await lookup(select, phones, names, raw)));
  } finally {
    await db.end();
  }
})().catch(e => { process.stderr.write(String(e.code || e.message)); process.exit(1); });
