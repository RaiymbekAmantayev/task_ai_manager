import { useEffect, useState } from "react";
import { api, fmtDate, qs } from "../api";
import { useAuth } from "../auth";
import { label } from "../labels";
import { Badge, Card, ErrorBox, Field, JsonView, KV, Modal, Notice, Page, Select, Table, Tabs, useAction, useLoad } from "../ui";
import { KNOWLEDGE_TYPES, ProjectPicker, roleOptions, useRoles } from "./common";

// ---------- users & invitations ----------

/** Active projects a person works in. */
function ProjectChecks({ value, onChange }: { value: string[]; onChange: (v: string[]) => void }) {
  const list = useLoad(() => api.get("/projects?status=ACTIVE"), []);
  const projects: any[] = list.data?.items ?? [];
  return (
    <div className="checks">
      {projects.map((p) => (
        <label key={p.id} className="check">
          <input type="checkbox" checked={value.includes(p.id)} onChange={(e) => onChange(e.target.checked ? [...value, p.id] : value.filter((v) => v !== p.id))} />
          {p.name}
        </label>
      ))}
    </div>
  );
}

const ROLE_BASES = [
  { value: "REPORTER", label: "Автор обращений: создаёт задачи, видит только свои" },
  { value: "VIEWER", label: "Наблюдатель: видит все задачи своих проектов" },
  { value: "DEVELOPER", label: "Разработчик: ведёт задачи, видит код и расследования" },
];

function RolesCard({ roles, catalog, reload }: { roles: any[]; catalog: any[]; reload: () => void }) {
  const { me } = useAuth();
  const act = useAction();
  const [edit, setEdit] = useState<any>(null);
  const template = (code: string): string[] => roles.find((r) => r.code === code)?.permissions ?? [];
  const names: Record<string, string> = Object.fromEntries(catalog.map((p: any) => [p.code, p.description]));
  const setBase = (base: string) => setEdit((e: any) => ({ ...e, base, permissions: template(base) }));
  const toggle = async (r: any) => {
    await act.run(() => api.patch(`/roles/${r.code}`, { archived: !r.archived_at }), r.archived_at ? "Роль возвращена" : "Роль убрана из списка. У тех, кому она уже дана, она остаётся.");
    reload();
  };
  return (
    <Card
      title="Роли"
      actions={me?.is_owner && <button className="small" onClick={() => setEdit({ name: "", base: "REPORTER", permissions: template("REPORTER") })}>Добавить роль</button>}
    >
      <ErrorBox error={edit ? null : act.error} />
      <Notice text={act.notice} />
      <Table
        rows={roles.filter((r) => r.code !== "OWNER")}
        columns={[
          { key: "name", title: "Название", render: (r: any) => <>{r.name}{r.archived_at && <span className="muted small"> · убрана</span>}</> },
          { key: "base", title: "Основа", render: (r: any) => label(r.base) },
          { key: "permissions", title: "Права", render: (r: any) => <span className="small">{r.permissions.map((p: string) => names[p] ?? p).join(", ")}</span> },
          { key: "users", title: "Людей" },
          {
            key: "a",
            title: "",
            render: (r: any) =>
              me?.is_owner && !r.builtin && (
                <div className="actions">
                  <button className="ghost small" onClick={() => setEdit({ code: r.code, name: r.name, base: r.base, permissions: r.permissions })}>Изменить</button>
                  <button className="ghost small" onClick={() => toggle(r)}>{r.archived_at ? "Вернуть" : "Убрать"}</button>
                </div>
              ),
          },
        ]}
      />
      {edit && (
        <Modal title={edit.code ? "Изменить роль" : "Новая роль"} onClose={() => setEdit(null)}>
          <ErrorBox error={act.error} />
          <Field label="Название">
            <input value={edit.name} maxLength={60} placeholder="Например, Бухгалтер" onChange={(e) => setEdit({ ...edit, name: e.target.value })} />
          </Field>
          {!edit.code && (
            <Field label="Основа" hint="Потом изменить нельзя.">
              <Select value={edit.base} onChange={setBase} options={ROLE_BASES} />
            </Field>
          )}
          <p className="muted small">
            Права. {edit.code ? "Изменения получат только те, кому роль дадут после сохранения." : "Можно оставить как есть."}
          </p>
          <div className="checks">
            {template("DEVELOPER").map((p) => (
              <label key={p} className="check" title={p}>
                <input
                  type="checkbox"
                  checked={edit.permissions.includes(p)}
                  onChange={(e) => setEdit({ ...edit, permissions: e.target.checked ? [...edit.permissions, p] : edit.permissions.filter((x: string) => x !== p) })}
                />
                {names[p] ?? p}
              </label>
            ))}
          </div>
          <button
            disabled={act.busy || !edit.name.trim()}
            onClick={async () => {
              const { code, base, ...body } = edit;
              const r = await act.run(() => (code ? api.patch(`/roles/${code}`, body) : api.post("/roles", { ...body, base })), code ? "Роль сохранена" : "Роль добавлена, её можно выбрать в приглашении");
              if (r) {
                setEdit(null);
                reload();
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
    </Card>
  );
}

export function UsersPage() {
  const users = useLoad(() => api.get("/users"), []);
  const invites = useLoad(() => api.get("/invitations"), []);
  const perms = useLoad(() => api.get("/permissions"), []);
  const { me } = useAuth();
  const members = useLoad(() => (me?.is_owner ? api.get("/users/memberships") : Promise.resolve(null)), [me?.is_owner]);
  const projectsOf = (id: string): any[] => (members.data?.items ?? []).filter((m: any) => m.user_id === id);
  const act = useAction();
  const [inv, setInv] = useState<any>(null);
  const [created, setCreated] = useState<any>(null);
  const [invEdit, setInvEdit] = useState<any>(null);
  const projects = useLoad(() => api.get("/projects"), []);
  const projectName = (id: string) => projects.data?.items?.find((p: any) => p.id === id)?.name ?? "?";
  const [edit, setEdit] = useState<any>(null);
  const [permEdit, setPermEdit] = useState<any>(null);
  const roles = useRoles();

  const openPerms = async (u: any) => {
    const r = await act.run(() => api.get(`/users/${u.id}/permissions`));
    if (r) setPermEdit({ user: u, permissions: r.global ?? [] });
  };

  return (
    <Page title="Пользователи" actions={<button onClick={() => setInv({ role: "DEVELOPER", display_name: "", intended_telegram_id: "" })}>Пригласить</button>}>
      <ErrorBox error={act.error || users.error || members.error} />
      <Notice text={act.notice} />
      <Card title="Пользователи">
        <Table
          rows={users.data?.items}
          columns={[
            { key: "display_name", title: "Имя" },
            { key: "telegram_username", title: "Telegram", render: (u: any) => (u.telegram_username ? "@" + u.telegram_username : u.telegram_id ?? "—") },
            { key: "role", title: "Роль", render: (u: any) => <Badge value={u.role} /> },
            {
              key: "projects",
              title: "Проекты",
              render: (u: any) => <span className="small">{u.role === "OWNER" ? "все" : projectsOf(u.id).map((m) => m.project_name).join(", ") || "—"}</span>,
            },
            { key: "status", title: "Статус", render: (u: any) => <Badge value={u.status} /> },
            { key: "created_at", title: "Создан", render: (u: any) => fmtDate(u.created_at) },
            {
              key: "a",
              title: "",
              render: (u: any) =>
                u.role !== "OWNER" && (
                  <div className="actions">
                    <button
                      className="ghost small"
                      disabled={me?.is_owner && !members.data}
                      onClick={() => setEdit({ id: u.id, display_name: u.display_name, role: u.role, oldRole: u.role, timezone: u.timezone, projects: projectsOf(u.id).map((m) => m.project_id) })}
                    >
                      Изменить
                    </button>
                    <button className="ghost small" onClick={() => openPerms(u)}>
                      Права
                    </button>
                    <button
                      className="ghost small"
                      onClick={async () => {
                        await act.run(() => api.post(`/users/${u.id}/${u.status === "ACTIVE" ? "deactivate" : "reactivate"}`), "Готово");
                        users.reload();
                      }}
                    >
                      {u.status === "ACTIVE" ? "Деактивировать" : "Активировать"}
                    </button>
                  </div>
                ),
            },
          ]}
        />
      </Card>
      <RolesCard roles={roles.data ?? []} catalog={perms.data?.permissions ?? []} reload={roles.reload} />
      <Card title="Приглашения">
        <Table
          rows={invites.data?.items}
          empty="Приглашений нет"
          columns={[
            { key: "display_name", title: "Для" },
            { key: "role", title: "Роль", render: (i: any) => <Badge value={i.role} /> },
            { key: "projects", title: "Проекты", render: (i: any) => <span className="small">{(i.project_grants ?? []).map((g: any) => projectName(g.project_id)).join(", ") || "—"}</span> },
            { key: "intended_telegram_id", title: "Telegram ID", render: (i: any) => i.intended_telegram_id ?? "любой" },
            { key: "expires_at", title: "Истекает", render: (i: any) => (i.expires_at ? fmtDate(i.expires_at) : "бессрочно") },
            { key: "state", title: "Состояние", render: (i: any) => (i.redeemed_at ? "использовано" : i.revoked_at ? "отозвано" : i.expires_at && new Date(i.expires_at) < new Date() ? "истекло" : "активно") },
            {
              key: "a",
              title: "",
              render: (i: any) =>
                !i.redeemed_at &&
                !i.revoked_at && (
                  <div className="actions">
                    {me?.is_owner && (
                      <button
                        className="ghost small"
                        onClick={() => setInvEdit({ id: i.id, name: i.display_name, role: i.role, oldRole: i.role, projects: (i.project_grants ?? []).map((g: any) => g.project_id) })}
                      >
                        Изменить
                      </button>
                    )}
                    <button
                      className="ghost small"
                      onClick={async () => {
                        await act.run(() => api.post(`/invitations/${i.id}/revoke`), "Отозвано");
                        invites.reload();
                      }}
                    >
                      Отозвать
                    </button>
                  </div>
                ),
            },
          ]}
        />
      </Card>
      {inv && (
        <Modal title="Новое приглашение" onClose={() => setInv(null)}>
          <ErrorBox error={act.error} />
          <Field label="Имя">
            <input value={inv.display_name} onChange={(e) => setInv({ ...inv, display_name: e.target.value })} />
          </Field>
          <Field label="Роль">
            <Select value={inv.role} onChange={(v) => setInv({ ...inv, role: v })} options={roleOptions(roles.data)} />
          </Field>
          <Field label="Проекты" hint="Без проекта бот не сможет принять от человека задачу.">
            <ProjectChecks value={inv.projects ?? []} onChange={(projects) => setInv({ ...inv, projects })} />
          </Field>
          <Field label="Telegram ID (необязательно)" hint="Оставьте пустым, если не знаете: отправьте человеку ссылку. Ссылка бессрочная и одноразовая: войдёт тот, кто откроет её первым. Ненужную отзовите в списке.">
            <input value={inv.intended_telegram_id} onChange={(e) => setInv({ ...inv, intended_telegram_id: e.target.value.replace(/\D/g, "") })} />
          </Field>
          <button
            disabled={act.busy || !inv.display_name}
            onClick={async () => {
              const { projects, ...body } = inv;
              const r = await act.run(() =>
                api.post("/invitations", {
                  ...body,
                  intended_telegram_id: inv.intended_telegram_id ? Number(inv.intended_telegram_id) : null,
                  project_grants: (projects ?? []).map((p: string) => ({ project_id: p, project_role: inv.role })),
                }),
              );
              if (r) {
                setInv(null);
                setCreated(r);
                invites.reload();
              }
            }}
          >
            Создать
          </button>
        </Modal>
      )}
      {invEdit && (
        <Modal title={`Приглашение: ${invEdit.name ?? "без имени"}`} onClose={() => setInvEdit(null)}>
          <ErrorBox error={act.error} />
          <p className="muted small">Ссылка останется прежней.</p>
          <Field label="Роль">
            <Select value={invEdit.role} onChange={(v) => setInvEdit({ ...invEdit, role: v })} options={roleOptions(roles.data, invEdit.oldRole)} />
          </Field>
          <Field label="Проекты" hint="Без проекта бот не сможет принять от человека задачу.">
            <ProjectChecks value={invEdit.projects} onChange={(projects) => setInvEdit({ ...invEdit, projects })} />
          </Field>
          <button
            disabled={act.busy}
            onClick={async () => {
              const r = await act.run(async () => {
                await api.patch(`/invitations/${invEdit.id}`, { role: invEdit.role, project_ids: invEdit.projects });
                return true;
              }, "Приглашение изменено");
              if (r) {
                setInvEdit(null);
                invites.reload();
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
      {created && (
        <Modal title="Приглашение создано" onClose={() => setCreated(null)}>
          <div className="alert warn">{created.note}</div>
          {created.invite_link && (
            <Field label="Ссылка">
              <input readOnly value={created.invite_link} onFocus={(e) => e.target.select()} />
            </Field>
          )}
          <Field label="Или команда боту">
            <input readOnly value={created.start_command} onFocus={(e) => e.target.select()} />
          </Field>
        </Modal>
      )}
      {edit && (
        <Modal title="Пользователь" onClose={() => setEdit(null)}>
          <ErrorBox error={act.error} />
          <Field label="Имя">
            <input value={edit.display_name} onChange={(e) => setEdit({ ...edit, display_name: e.target.value })} />
          </Field>
          <Field label="Роль">
            <Select value={edit.role} onChange={(v) => setEdit({ ...edit, role: v })} options={roleOptions(roles.data, edit.oldRole)} />
          </Field>
          {me?.is_owner && edit.role !== edit.oldRole && (
            <div className="alert warn">Права человека заменятся на права новой роли во всех его проектах. Настроенное вручную сбросится.</div>
          )}
          {me?.is_owner && (
            <Field label="Проекты" hint="Без проекта бот не сможет принять от человека задачу.">
              <ProjectChecks value={edit.projects} onChange={(projects) => setEdit({ ...edit, projects })} />
            </Field>
          )}
          <Field label="Часовой пояс">
            <input value={edit.timezone} onChange={(e) => setEdit({ ...edit, timezone: e.target.value })} />
          </Field>
          <button
            disabled={act.busy || !edit.display_name.trim()}
            onClick={async () => {
              const person = { display_name: edit.display_name, timezone: edit.timezone };
              const r = await act.run(async () => {
                if (me?.is_owner) await api.put(`/users/${edit.id}/access`, { role: edit.role, project_ids: edit.projects });
                return api.patch(`/users/${edit.id}`, me?.is_owner ? person : { ...person, role: edit.role });
              }, "Сохранено");
              if (r) {
                setEdit(null);
                users.reload();
                members.reload();
                roles.reload();
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
      {permEdit && (
        <Modal title={`Глобальные права: ${permEdit.user.display_name}`} onClose={() => setPermEdit(null)}>
          <p className="muted small">Глобальные права действуют во всех проектах. Права в конкретном проекте настраиваются на странице проекта.</p>
          <div className="checks">
            {(perms.data?.permissions ?? [])
              .filter((p: any) => p.scope_kind !== "PROJECT")
              .map((p: any) => (
                <label key={p.code} className="check" title={p.description}>
                  <input
                    type="checkbox"
                    checked={permEdit.permissions.includes(p.code)}
                    onChange={(e) =>
                      setPermEdit({ ...permEdit, permissions: e.target.checked ? [...permEdit.permissions, p.code] : permEdit.permissions.filter((x: string) => x !== p.code) })
                    }
                  />
                  {p.code}
                </label>
              ))}
          </div>
          <button
            onClick={async () => {
              await act.run(() => api.put(`/users/${permEdit.user.id}/permissions`, { permissions: permEdit.permissions }), "Права сохранены");
              setPermEdit(null);
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
    </Page>
  );
}

// ---------- notifications ----------

export function NotificationsPage() {
  const [unread, setUnread] = useState(false);
  const list = useLoad(() => api.get("/notifications" + qs({ unread: unread || undefined, limit: 100 })), [unread]);
  const prefs = useLoad(() => api.get("/notifications/preferences"), []);
  const act = useAction();
  return (
    <Page
      title="Уведомления"
      actions={
        <button
          className="secondary"
          onClick={async () => {
            await act.run(() => api.post("/notifications/read-all"));
            list.reload();
          }}
        >
          Прочитать все
        </button>
      }
    >
      <ErrorBox error={act.error || list.error} />
      <label className="check">
        <input type="checkbox" checked={unread} onChange={(e) => setUnread(e.target.checked)} /> Только непрочитанные
      </label>
      <Card>
        <Table
          rows={list.data?.items}
          empty="Уведомлений нет"
          columns={[
            { key: "created_at", title: "Когда", render: (n: any) => fmtDate(n.created_at) },
            { key: "title", title: "Событие", render: (n: any) => (n.link_url ? <a href={n.link_url}>{n.title}</a> : n.title) },
            { key: "body", title: "Текст", render: (n: any) => <span className="small">{n.body}</span> },
            {
              key: "read",
              title: "",
              render: (n: any) =>
                !n.read_at && (
                  <button
                    className="ghost small"
                    onClick={async () => {
                      await act.run(() => api.post(`/notifications/${n.id}/read`));
                      list.reload();
                    }}
                  >
                    Прочитано
                  </button>
                ),
            },
          ]}
        />
      </Card>
      <Card title="Доставка в Telegram">
        <Table
          rows={prefs.data?.items}
          rowKey={(p: any) => p.event_type}
          empty="Используются настройки по умолчанию"
          columns={[
            { key: "event_type", title: "Событие" },
            {
              key: "telegram",
              title: "Telegram",
              render: (p: any) => (
                <input
                  type="checkbox"
                  checked={p.telegram}
                  onChange={async (e) => {
                    const items = (prefs.data?.items ?? []).map((x: any) => (x.event_type === p.event_type ? { ...x, telegram: e.target.checked } : x));
                    await act.run(() => api.put("/notifications/preferences", { items }));
                    prefs.reload();
                  }}
                />
              ),
            },
          ]}
        />
      </Card>
    </Page>
  );
}

// ---------- audit ----------

export function AuditPage() {
  const { me } = useAuth();
  const [tab, setTab] = useState("log");
  const [f, setF] = useState({ action: "", project_id: "" });
  const log = useLoad(() => api.get("/audit-logs" + qs({ ...f, limit: 200 })), [f.action, f.project_id]);
  const denied = useLoad(() => (tab === "denied" ? api.get("/audit-logs/access-denied?limit=200") : Promise.resolve(null)), [tab]);
  const act = useAction();
  const [verify, setVerify] = useState<any>(null);
  return (
    <Page
      title="Аудит"
      actions={
        me?.is_owner && (
          <button
            className="secondary"
            onClick={async () => {
              const r = await act.run(() => api.get("/audit-logs/verify"));
              if (r) setVerify(r);
            }}
          >
            Проверить целостность цепочки
          </button>
        )
      }
    >
      <ErrorBox error={act.error} />
      {verify && (verify.intact ? <div className="alert ok">Цепочка цела: проверено записей — {verify.checked}.</div> : <div className="alert error">Нарушение цепочки на записи #{verify.broken_at} (проверено {verify.checked}).</div>)}
      <Tabs active={tab} onChange={setTab} tabs={[{ key: "log", label: "Журнал действий" }, { key: "denied", label: "Отказы в доступе" }]} />
      {tab === "log" && (
        <Card>
          <div className="filters">
            <input placeholder="действие (префикс, напр. task.)" value={f.action} onChange={(e) => setF({ ...f, action: e.target.value })} />
            <ProjectPicker value={f.project_id} onChange={(v) => setF({ ...f, project_id: v })} />
          </div>
          <ErrorBox error={log.error} />
          <Table
            rows={log.data?.items}
            columns={[
              { key: "occurred_at", title: "Когда", render: (e: any) => fmtDate(e.occurred_at) },
              { key: "actor", title: "Кто", render: (e: any) => e.actor_name ?? e.actor_kind },
              { key: "channel", title: "Канал" },
              { key: "action", title: "Действие", render: (e: any) => <span className="mono">{e.action}</span> },
              { key: "resource", title: "Объект", render: (e: any) => `${e.resource_type ?? ""} ${e.resource_id ? String(e.resource_id).slice(0, 8) : ""}` },
              { key: "details", title: "Детали", render: (e: any) => (e.details ? <details><summary>…</summary><JsonView value={e.details} /></details> : "—") },
            ]}
          />
        </Card>
      )}
      {tab === "denied" && (
        <Card>
          <Table
            rows={denied.data?.items}
            columns={[
              { key: "occurred_at", title: "Когда", render: (e: any) => fmtDate(e.occurred_at) },
              { key: "result", title: "Результат", render: (e: any) => <Badge value={e.result} /> },
              { key: "action", title: "Действие" },
              { key: "permission_code", title: "Право", render: (e: any) => e.permission_code ?? "—" },
              { key: "who", title: "Кто", render: (e: any) => e.actor_user_id?.slice(0, 8) ?? e.telegram_id ?? "—" },
              { key: "channel", title: "Канал" },
              { key: "ip", title: "IP", render: (e: any) => e.ip ?? "—" },
            ]}
          />
        </Card>
      )}
    </Page>
  );
}

// ---------- system ----------

export function SystemPage() {
  const { me } = useAuth();
  const h = useLoad(() => api.get("/system/health"), []);
  const settings = useLoad(() => api.get("/system/settings"), []);
  const sessions = useLoad(() => api.get("/auth/sessions"), []);
  const act = useAction();
  const d = h.data;
  const labels: Record<string, string> = {
    "customer_approval.recorded_external_enabled": "Разрешить фиксацию внешнего согласования ТЗ (с доказательством)",
    maintenance_mode: "Режим обслуживания",
  };
  return (
    <Page title="Система" actions={<button className="ghost" onClick={h.reload}>Обновить</button>}>
      <ErrorBox error={h.error || act.error} />
      <Notice text={act.notice} />
      {d && (
        <div className="grid two">
          <Card title="Состояние">
            <KV
              items={[
                ["Версия", d.version],
                ["Запущено", fmtDate(d.started_at)],
                ["Аптайм", `${Math.floor(d.uptime_seconds / 3600)} ч ${Math.floor((d.uptime_seconds % 3600) / 60)} мин`],
                ["База данных", <Badge value={d.database?.status === "ok" ? "HEALTHY" : "DOWN"} title={d.database?.error} />],
                ["AI", <Badge value={d.ai?.mode} title={d.ai?.reason} />],
                ["Telegram", d.telegram?.enabled === false ? "выключен" : <Badge value={d.telegram?.ok ? "HEALTHY" : "DEGRADED"} title={d.telegram?.last_error} />],
                ["Фоновые задачи", `обработано ${d.workers?.processed ?? 0}, ошибок ${d.workers?.failed ?? 0}`],
                ["Последний бэкап", fmtDate(d.backups?.last_success_at)],
              ]}
            />
          </Card>
          <Card title="Подробно">
            <JsonView value={{ telegram: d.telegram, queues: d.queues, connectors: d.connectors }} />
          </Card>
        </div>
      )}
      {me?.is_owner && (
        <Card title="Системные настройки">
          {(settings.data?.items ?? []).filter((s: any) => s.key in labels).map((s: any) => (
            <label key={s.key} className="check">
              <input
                type="checkbox"
                checked={!!s.value}
                onChange={async (e) => {
                  await act.run(() => api.put(`/system/settings/${s.key}`, { value: e.target.checked }), "Сохранено");
                  settings.reload();
                }}
              />
              {labels[s.key] ?? s.key}
            </label>
          ))}
        </Card>
      )}
      <Card title="Мои сессии">
        <Table
          rows={sessions.data?.items}
          columns={[
            { key: "created_at", title: "Создана", render: (s: any) => fmtDate(s.created_at) },
            { key: "last_seen_at", title: "Активность", render: (s: any) => fmtDate(s.last_seen_at) },
            { key: "ip", title: "IP", render: (s: any) => s.ip ?? "—" },
            { key: "user_agent", title: "Браузер", render: (s: any) => <span className="small">{s.user_agent ?? "—"}</span> },
            { key: "current", title: "", render: (s: any) => (s.current ? <Badge value="ACTIVE" title="Текущая" /> : "") },
            {
              key: "a",
              title: "",
              render: (s: any) =>
                !s.current && (
                  <button
                    className="ghost small"
                    onClick={async () => {
                      await act.run(() => api.del(`/auth/sessions/${s.id}`), "Сессия завершена");
                      sessions.reload();
                    }}
                  >
                    Завершить
                  </button>
                ),
            },
          ]}
        />
      </Card>
    </Page>
  );
}

// ---------- knowledge ----------

export function KnowledgePage() {
  const [pid, setPid] = useState(localStorage.getItem("pam.project") ?? "");
  const [f, setF] = useState({ type: "", q: "" });
  const list = useLoad(() => (pid ? api.get("/knowledge" + qs({ project_id: pid, ...f, limit: 100 })) : Promise.resolve({ items: [] })), [pid, f.type, f.q]);
  const act = useAction();
  const [edit, setEdit] = useState<any>(null);
  return (
    <Page title="База знаний проекта" actions={pid && <button onClick={() => setEdit({ knowledge_type: "ARCHITECTURE", title: "", content: "", source_type: "MANUAL", confidence: "HIGH", verification_status: "VERIFIED" })}>Новая запись</button>}>
      <div className="filters">
        <ProjectPicker value={pid} onChange={setPid} allowAll={false} />
        <Select value={f.type} onChange={(v) => setF({ ...f, type: v })} options={KNOWLEDGE_TYPES} placeholder="Все разделы" />
        <input placeholder="Поиск по тексту" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
      </div>
      <ErrorBox error={act.error || list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Записей нет"
          columns={[
            { key: "title", title: "Заголовок", render: (k: any) => <a href="#" onClick={(e) => { e.preventDefault(); setEdit({ ...k }); }}>{k.title}</a> },
            { key: "knowledge_type", title: "Раздел" },
            { key: "snippet", title: "Фрагмент", render: (k: any) => <span className="small">{k.snippet ?? k.content?.slice(0, 120)}</span> },
            { key: "confidence", title: "Достоверность", render: (k: any) => <Badge value={k.confidence} /> },
            { key: "ai", title: "", render: (k: any) => (k.verification_status === "OUTDATED" ? <span className="muted small">устарело</span> : k.source_type === "REPO_DOC" ? <span className="muted small">из файла</span> : k.ai_generated ? <Badge value="AI" /> : "") },
            { key: "updated_at", title: "Обновлено", render: (k: any) => fmtDate(k.updated_at) },
          ]}
        />
      </Card>
      {edit && (
        <Modal title={edit.id ? "Запись базы знаний" : "Новая запись"} onClose={() => setEdit(null)}>
          {edit.source_type === "REPO_DOC" && <div className="alert warn">Запись создана из файла {edit.source_ref?.split(":").slice(1).join(":")}. Меняйте сам файл: правки здесь заменятся, когда он обновится.</div>}
          <Field label="Раздел">
            <Select value={edit.knowledge_type} onChange={(v) => setEdit({ ...edit, knowledge_type: v })} options={KNOWLEDGE_TYPES} />
          </Field>
          <Field label="Заголовок">
            <input value={edit.title} onChange={(e) => setEdit({ ...edit, title: e.target.value })} />
          </Field>
          <Field label="Содержание">
            <textarea className="tall" value={edit.content} onChange={(e) => setEdit({ ...edit, content: e.target.value })} />
          </Field>
          <div className="row">
            <Field label="Источник">
              <input value={edit.source_ref ?? ""} onChange={(e) => setEdit({ ...edit, source_ref: e.target.value })} placeholder="файл, ссылка, задача" />
            </Field>
            <Field label="Достоверность">
              <Select value={edit.confidence} onChange={(v) => setEdit({ ...edit, confidence: v })} options={["HIGH", "MEDIUM", "LOW"]} />
            </Field>
          </div>
          <div className="actions">
            <button
              disabled={!edit.title || act.busy}
              onClick={async () => {
                const body = { project_id: pid, knowledge_type: edit.knowledge_type, title: edit.title, content: edit.content, source_type: edit.source_type || "MANUAL", source_ref: edit.source_ref ?? "", confidence: edit.confidence, verification_status: edit.verification_status || "VERIFIED" };
                const r = await act.run(() => (edit.id ? api.patch(`/knowledge/${edit.id}`, body) : api.post("/knowledge", body)));
                if (r) {
                  setEdit(null);
                  list.reload();
                }
              }}
            >
              Сохранить
            </button>
            {edit.id && (
              <button
                className="danger"
                onClick={async () => {
                  await act.run(() => api.del(`/knowledge/${edit.id}`));
                  setEdit(null);
                  list.reload();
                }}
              >
                Удалить
              </button>
            )}
          </div>
        </Modal>
      )}
    </Page>
  );
}

// ---------- repositories & code intelligence ----------

export function RepositoriesPage() {
  const [pid, setPid] = useState(localStorage.getItem("pam.project") ?? "");
  const repos = useLoad(() => (pid ? api.get(`/repositories?project_id=${pid}`) : Promise.resolve({ items: [] })), [pid]);
  const act = useAction();
  const [add, setAdd] = useState<any>(null);
  const tokens = useLoad(() => (add ? api.get("/repositories/token-sources") : Promise.resolve({ items: [] })), [!!add]);
  const [sel, setSel] = useState<any>(null);
  return (
    <Page title="Репозитории" actions={pid && <button onClick={() => setAdd({ provider: "GITHUB", url: "", default_branch: "main", credential: "" })}>Подключить</button>}>
      <div className="filters">
        <ProjectPicker value={pid} onChange={setPid} allowAll={false} />
      </div>
      <ErrorBox error={act.error || repos.error} />
      <Notice text={act.notice} />
      <Card>
        <Table
          rows={repos.data?.items}
          empty="Репозитории не подключены"
          columns={[
            { key: "url", title: "URL", render: (r: any) => <a href="#" onClick={(e) => { e.preventDefault(); setSel(r); }}>{r.url}</a> },
            { key: "provider", title: "Провайдер" },
            { key: "default_branch", title: "Ветка", render: (r: any) => (r.provider === "SSH" ? "—" : r.default_branch) },
            { key: "has_credential", title: "Доступ", render: (r: any) => (r.provider === "SSH" ? "ключ SSH" : r.has_credential ? "токен сохранён" : "публичный") },
            { key: "status", title: "Статус", render: (r: any) => <Badge value={r.status} title={r.last_error ?? ""} /> },
            { key: "last_fetched_at", title: "Обновлено", render: (r: any) => (r.last_fetched_at ? fmtDate(r.last_fetched_at) : "—") },
            { key: "last_scanned_sha", title: "Версия", render: (r: any) => <span className="mono small">{r.last_scanned_sha?.slice(0, 10) ?? "—"}</span> },
            {
              key: "a",
              title: "",
              render: (r: any) => (
                <span style={{ whiteSpace: "nowrap" }}>
                  <button
                    className="ghost small"
                    onClick={async () => {
                      await act.run(() => api.post(`/repositories/${r.id}/scans`, { full: true }), "Обновление запущено: код только читается");
                      repos.reload();
                      setSel(r);
                    }}
                  >
                    Обновить сейчас
                  </button>
                  <button className="ghost small" onClick={() => setSel({ ...r, _edit: Date.now() })}>
                    Изменить
                  </button>
                </span>
              ),
            },
          ]}
        />
        <p className="muted small">Источники обновляются сами каждые 5 часов. Файлы .md из корня и папки docs/ (кроме README и CLAUDE) попадают в базу знаний. Код читается только для анализа, файлы с секретами (.env, ключи) пропускаются.</p>
      </Card>
      {sel && (
        <RepoDetail
          key={sel.id + ":" + (sel._edit ?? "")}
          repo={sel}
          onChanged={(r) => {
            setSel(r);
            repos.reload();
          }}
        />
      )}
      {add && (
        <Modal title="Подключить репозиторий" onClose={() => setAdd(null)}>
          <ErrorBox error={act.error} />
          <Field label="Провайдер">
            <Select
              value={add.provider}
              onChange={(v) => setAdd({ ...add, provider: v })}
              options={[
                { value: "GITHUB", label: "GitHub" },
                { value: "GITLAB", label: "GitLab" },
                { value: "BITBUCKET", label: "Bitbucket" },
                { value: "GENERIC_GIT", label: "Другой git (https)" },
                { value: "SSH", label: "Папка на сервере (SSH, только чтение)" },
              ]}
            />
          </Field>
          {add.provider === "SSH" ? (
            <>
              <Field label="Адрес папки на сервере">
                <input value={add.url} onChange={(e) => setAdd({ ...add, url: e.target.value })} placeholder="ssh://pam-reader@203.0.113.10:22/var/www/webhooks" />
              </Field>
              <p className="muted small">
                Пароль не нужен. После подключения система покажет свой публичный ключ — его нужно добавить на сервер с ограничением «только чтение файлов».
                Файлы .env, ключи и сертификаты не скачиваются.
              </p>
            </>
          ) : (
            <>
              <Field label="URL репозитория (https)">
                <input value={add.url} onChange={(e) => setAdd({ ...add, url: e.target.value, credential_from: "" })} placeholder="https://github.com/user/repo" />
              </Field>
              <Field label="Ветка по умолчанию">
                <input value={add.default_branch} onChange={(e) => setAdd({ ...add, default_branch: e.target.value })} />
              </Field>
              <p className="muted small">Если такой ветки нет, при сканировании будет взята основная ветка репозитория.</p>
              {(() => {
                const saved = (tokens.data?.items ?? []).filter((r: any) => urlHost(r.url) === urlHost(add.url));
                return (
                  <>
                    {saved.length > 0 && (
                      <Field label="Сохранённый токен" hint="Сработает, если этому токену на GitHub открыт и новый репозиторий.">
                        <Select
                          value={add.credential_from ?? ""}
                          onChange={(v) => setAdd({ ...add, credential_from: v, credential: "" })}
                          options={saved.map((r: any) => ({ value: r.id, label: `Взять токен от ${r.url.replace(/^https:\/\/[^/]+\//, "")}` }))}
                          placeholder="Не использовать"
                        />
                      </Field>
                    )}
                    {!add.credential_from && (
                      <Field label="Токен (read-only, для приватных репозиториев)">
                        <input type="password" autoComplete="off" value={add.credential} onChange={(e) => setAdd({ ...add, credential: e.target.value })} placeholder="github_pat_…" />
                      </Field>
                    )}
                  </>
                );
              })()}
            </>
          )}
          <button
            disabled={!(add.provider === "SSH" ? /^ssh:\/\//.test(add.url.trim()) : /^https:\/\//.test(add.url.trim())) || act.busy}
            onClick={async () => {
              const body = add.provider === "SSH" ? { provider: "SSH", url: add.url.trim(), project_id: pid } : { ...add, credential_from: add.credential_from || null, project_id: pid };
              const r: any = await act.run(() => api.post("/repositories", body), add.provider === "SSH" ? "Источник добавлен. Добавьте ключ на сервер по инструкции ниже." : "Репозиторий подключён");
              if (r) {
                setAdd(null);
                repos.reload();
                setSel(r);
              }
            }}
          >
            Подключить
          </button>
        </Modal>
      )}
    </Page>
  );
}

function urlHost(u: string) {
  try {
    return new URL(u.trim()).host;
  } catch {
    return "";
  }
}

function RepoDetail({ repo, onChanged }: { repo: any; onChanged: (r: any | null) => void }) {
  const [tab, setTab] = useState("scans");
  const act = useAction();
  const [edit, setEdit] = useState<any>(repo._edit ? { url: repo.url, default_branch: repo.default_branch, credential: "", change_token: false } : null);
  const [confirmDel, setConfirmDel] = useState(false);
  const [q, setQ] = useState("");
  const scans = useLoad(() => api.get(`/repositories/${repo.id}/scans`), [repo.id]);
  const files = useLoad(() => (tab === "files" ? api.get(`/repositories/${repo.id}/files` + qs({ path: q, limit: 200 })) : Promise.resolve(null)), [repo.id, tab, q]);
  const symbols = useLoad(() => (tab === "symbols" ? api.get(`/repositories/${repo.id}/symbols` + qs({ q, limit: 200 })) : Promise.resolve(null)), [repo.id, tab, q]);
  const items: any[] = scans.data?.items ?? [];
  const latest = items[0];
  const lastGood = items.find((s) => s.status === "SUCCEEDED" || s.status === "PARTIAL");
  const running = latest && (latest.status === "QUEUED" || latest.status === "RUNNING");
  useEffect(() => {
    if (!running) return;
    const t = setInterval(scans.reload, 3000);
    return () => clearInterval(t);
  }, [running]);
  return (
    <Card
      title={repo.url}
      actions={
        <>
          <button className="ghost small" onClick={scans.reload}>Обновить</button>
          <button className="ghost small" onClick={() => setEdit({ url: repo.url, default_branch: repo.default_branch, credential: "", change_token: false })}>Изменить</button>
          {confirmDel ? (
            <>
              <button
                className="danger small"
                disabled={act.busy}
                onClick={async () => {
                  const r = await act.run(() => api.del(`/repositories/${repo.id}`), "Репозиторий отключён");
                  if (r) onChanged(null);
                }}
              >
                Да, отключить
              </button>
              <button className="ghost small" onClick={() => setConfirmDel(false)}>Отмена</button>
            </>
          ) : (
            <button className="ghost small" onClick={() => setConfirmDel(true)}>Удалить</button>
          )}
        </>
      }
    >
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      {confirmDel && (
        <div className="alert warn">
          Репозиторий будет отключён: удалятся результаты сканирований, индекс файлов и сохранённый токен. Сам репозиторий на GitHub не изменится.
        </div>
      )}
      {repo.status === "ERROR" && repo.last_error && <div className="alert error">Последняя ошибка: {repo.last_error}</div>}
      {repo.provider === "SSH" && (
        <SSHSetup
          repo={repo}
          onResetHostKey={async () => {
            const r = await act.run(() => api.patch(`/repositories/${repo.id}`, { reset_host_key: true }), "Ключ сервера сброшен: при следующем сканировании он будет запомнен заново.");
            if (r) onChanged(r);
          }}
        />
      )}
      <Tabs active={tab} onChange={setTab} tabs={[{ key: "scans", label: "Сканирования" }, { key: "files", label: "Файлы" }, { key: "symbols", label: "Символы" }]} />
      {tab !== "scans" && <input placeholder={tab === "files" ? "путь" : "имя"} value={q} onChange={(e) => setQ(e.target.value)} />}
      {tab === "scans" && running && <p className="muted">Сканирование идёт… страница обновится сама.</p>}
      {tab === "scans" && latest?.status === "FAILED" && (
        <div className="alert error">
          <b>Последнее сканирование не удалось.</b>
          {(latest.errors ?? []).map((e: string, i: number) => (
            <pre key={i} className="small" style={{ whiteSpace: "pre-wrap", margin: "4px 0 0" }}>{e}</pre>
          ))}
        </div>
      )}
      {tab === "scans" && lastGood && <ScanSummary scan={lastGood} />}
      {tab === "scans" && (
        <Table
          rows={scans.data?.items}
          empty="Сканирований не было"
          columns={[
            { key: "created_at", title: "Когда", render: (s: any) => fmtDate(s.created_at) },
            { key: "mode", title: "Режим" },
            { key: "status", title: "Статус", render: (s: any) => <Badge value={s.status} /> },
            { key: "commit_sha", title: "Commit", render: (s: any) => <span className="mono small">{s.commit_sha?.slice(0, 10) ?? "—"}</span> },
            { key: "summary", title: "Итог", render: (s: any) => (s.summary && Object.keys(s.summary).length ? <details><summary>JSON</summary><JsonView value={s.summary} /></details> : "—") },
            { key: "errors", title: "Ошибки", render: (s: any) => (s.errors?.length ? <details><summary>{s.errors.length}</summary><pre className="small" style={{ whiteSpace: "pre-wrap" }}>{s.errors.join("\n")}</pre></details> : "—") },
          ]}
        />
      )}
      {tab === "files" && (
        <Table
          rows={files.data?.items}
          rowKey={(f: any) => f.path}
          columns={[
            { key: "path", title: "Путь", render: (f: any) => <span className="mono small">{f.path}</span> },
            { key: "language", title: "Язык", render: (f: any) => f.language ?? "—" },
            { key: "category", title: "Категория", render: (f: any) => <Badge value={f.category} title={f.excluded_reason ?? ""} /> },
            { key: "size_bytes", title: "Размер" },
          ]}
        />
      )}
      {tab === "symbols" && (
        <Table
          rows={symbols.data?.items}
          rowKey={(s: any) => `${s.file_path}:${s.line_start}:${s.name}`}
          columns={[
            { key: "kind", title: "Вид" },
            { key: "name", title: "Имя", render: (s: any) => <span className="mono">{s.name}</span> },
            { key: "file_path", title: "Файл", render: (s: any) => <span className="mono small">{s.file_path}:{s.line_start}</span> },
            { key: "signature", title: "Сигнатура", render: (s: any) => <span className="mono small">{s.signature ?? ""}</span> },
          ]}
        />
      )}
      {edit && (
        <Modal title="Изменить репозиторий" onClose={() => setEdit(null)}>
          <ErrorBox error={act.error} />
          <Field label="URL репозитория (https)">
            <input value={edit.url} onChange={(e) => setEdit({ ...edit, url: e.target.value })} placeholder="https://github.com/user/repo" />
          </Field>
          {repo.provider !== "SSH" && (
            <>
              <Field label="Ветка">
                <input value={edit.default_branch} onChange={(e) => setEdit({ ...edit, default_branch: e.target.value })} />
              </Field>
              <label className="small">
                <input type="checkbox" checked={edit.change_token} onChange={(e) => setEdit({ ...edit, change_token: e.target.checked })} /> Заменить токен
              </label>
            </>
          )}
          {edit.change_token && repo.provider !== "SSH" && (
            <Field label="Новый токен (пусто — удалить токен, репозиторий станет публичным)">
              <input type="password" autoComplete="off" value={edit.credential} onChange={(e) => setEdit({ ...edit, credential: e.target.value })} placeholder="github_pat_…" />
            </Field>
          )}
          <button
            disabled={!(repo.provider === "SSH" ? /^ssh:\/\//.test(edit.url.trim()) : /^https:\/\//.test(edit.url.trim())) || act.busy}
            onClick={async () => {
              const body: any = repo.provider === "SSH" ? { url: edit.url.trim() } : { url: edit.url.trim(), default_branch: edit.default_branch.trim() };
              if (edit.change_token) body.credential = edit.credential;
              const r = await act.run(() => api.patch(`/repositories/${repo.id}`, body), "Сохранено. Запустите сканирование заново.");
              if (r) {
                setEdit(null);
                onChanged(r);
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
    </Card>
  );
}

function topList(m: Record<string, number> | undefined, n = 8) {
  const e = Object.entries(m ?? {}).sort((a, b) => b[1] - a[1]).slice(0, n);
  return e.length ? e.map(([k, v]) => `${k} (${v})`).join(", ") : "—";
}

const CATEGORY_RU: Record<string, string> = {
  SOURCE: "код", TEST: "тесты", CONFIG: "конфиги", DOC: "документация", MIGRATION: "миграции", SCHEMA: "схемы БД",
  MANIFEST: "манифесты зависимостей", OTHER: "прочее", EXCLUDED_SECRET: "исключены (секреты)",
};

function ScanSummary({ scan }: { scan: any }) {
  const s = scan.summary ?? {};
  const cats = Object.fromEntries(Object.entries(s.categories ?? {}).map(([k, v]) => [CATEGORY_RU[k] ?? k, v as number]));
  return (
    <div className="card" style={{ margin: "8px 0", padding: 12 }}>
      <b>Результат анализа</b> <span className="muted small">от {fmtDate(scan.finished_at ?? scan.created_at)}, commit <span className="mono">{scan.commit_sha?.slice(0, 10) ?? "—"}</span></span>
      {s.note && <div className="alert warn" style={{ margin: "8px 0" }}>{s.note}</div>}
      <KV
        items={[
          ["Файлов", s.files ?? "—"],
          ["Документы для базы знаний", s.docs === undefined ? "—" : s.docs ? `${s.docs}, обновлено: ${s.docs_updated}` : "нет файлов .md в корне и в docs/"],
          ["Языки", topList(s.languages)],
          ["Фреймворки", s.frameworks?.length ? s.frameworks.join(", ") : "не определены"],
          ["Зависимостей", s.dependencies_count ?? 0],
          ["Символов в коде", `${s.symbols ?? 0} (${topList(s.symbol_kinds)})`],
          ["HTTP-маршрутов", s.routes ?? 0],
          ["Основные папки", topList(s.top_directories)],
          ["Категории файлов", topList(cats, 12)],
          ["Исключено файлов с секретами", s.excluded_secret_files ?? 0],
        ]}
      />
      {scan.status === "PARTIAL" && <p className="muted small">Часть файлов не удалось разобрать — подробности в колонке «Ошибки».</p>}
    </div>
  );
}

function sshParts(url: string) {
  const m = /^ssh:\/\/([^@/]+)@([^:/]+)(?::(\d+))?(\/.*)$/.exec(url ?? "");
  return m ? { user: m[1], host: m[2], port: m[3] ?? "22", path: m[4].replace(/\/+$/, "") } : { user: "pam-reader", host: "сервер", port: "22", path: "/var/www/app" };
}

function SSHSetup({ repo, onResetHostKey }: { repo: any; onResetHostKey: () => void }) {
  const [open, setOpen] = useState(!repo.last_scanned_sha);
  const p = sshParts(repo.url);
  const pub = repo.ssh_public_key ?? "";
  const home = `/home/${p.user}`;
  const script = [
    `# Работает на Ubuntu/Debian и AlmaLinux/Rocky/CentOS. Выполнять под пользователем с sudo.`,
    `CODE_DIR=${p.path}`,
    `READER=${p.user}`,
    ``,
    `# 1. Отдельный пользователь без пароля (войти по паролю под ним нельзя)`,
    `id "$READER" >/dev/null 2>&1 || sudo useradd -m -s /bin/bash "$READER"`,
    ``,
    `# 2. Право читать только папку с кодом`,
    `command -v setfacl >/dev/null || { command -v dnf >/dev/null && sudo dnf install -y acl || sudo apt-get install -y acl; }`,
    `sudo setfacl -R -m u:$READER:rX "$CODE_DIR"`,
    `sudo setfacl -R -d -m u:$READER:rX "$CODE_DIR"`,
    `# родительские папки: только «пройти», без просмотра содержимого`,
    `d=$(dirname "$CODE_DIR"); while [ "$d" != "/" ]; do sudo setfacl -m u:$READER:x "$d"; d=$(dirname "$d"); done`,
    `# запретить чтение .env и ключей на уровне сервера`,
    `sudo find "$CODE_DIR" \\( -name ".env" -o -name ".env.*" ! -name ".env.example" -o -name "*.key" -o -name "*.pem" \\) -exec setfacl -m u:$READER:--- {} +`,
    ``,
    `# 3. Ключ системы: только чтение файлов по SFTP, без команд и туннелей`,
    `SFTP=$(ls /usr/lib/openssh/sftp-server /usr/libexec/openssh/sftp-server 2>/dev/null | head -1)`,
    `sudo mkdir -p ${home}/.ssh`,
    `echo "restrict,command=\\"$SFTP -R\\" ${pub}" | sudo tee ${home}/.ssh/authorized_keys`,
    `sudo chown -R $READER: ${home}/.ssh && sudo chmod 700 ${home}/.ssh && sudo chmod 600 ${home}/.ssh/authorized_keys`,
    `command -v restorecon >/dev/null && sudo restorecon -R ${home}/.ssh || true   # SELinux (AlmaLinux)`,
    ``,
    `# 4. Проверка: должно вывести "OK: .env закрыт"`,
    `sudo -u $READER test -r "$CODE_DIR/.env" && echo "ВНИМАНИЕ: .env читается" || echo "OK: .env закрыт"`,
  ].join("\n");
  return (
    <div className="card" style={{ margin: "8px 0", padding: 12 }}>
      <div style={{ display: "flex", justifyContent: "space-between", alignItems: "center" }}>
        <b>Доступ к серверу {p.host}</b>
        <button className="ghost small" onClick={() => setOpen(!open)}>{open ? "Скрыть инструкцию" : "Показать инструкцию"}</button>
      </div>
      <p className="muted small" style={{ margin: "4px 0" }}>
        Ключ сервера: {repo.ssh_host_key ? <span className="mono">{repo.ssh_host_key}</span> : "ещё не подключались (запомнится при первом сканировании)"}
        {repo.ssh_host_key && (
          <button className="ghost small" onClick={onResetHostKey} style={{ marginLeft: 8 }}>
            Сбросить
          </button>
        )}
      </p>
      {open && (
        <>
          <p className="small">
            Выполните на сервере под администратором (sudo). Система получит право только <b>читать файлы</b> в папке <span className="mono">{p.path}</span> по SFTP: запускать команды, писать файлы и открывать туннели этим ключом нельзя.
            Файлы .env, ключи и сертификаты система не скачивает, а последние команды закрывают их и на уровне сервера.
          </p>
          <textarea readOnly value={script} rows={22} className="mono small" style={{ width: "100%" }} onFocus={(e) => e.currentTarget.select()} />
          <p className="muted small">
            Скрипт сам определяет систему (Ubuntu/Debian или AlmaLinux/CentOS) и путь к sftp-server. Порт SSH {p.port} должен быть доступен с этого компьютера.
            Затем нажмите «Сканировать».
          </p>
          <Field label="Только публичный ключ (если добавляете вручную)">
            <input readOnly value={repo.ssh_public_key ?? ""} className="mono small" onFocus={(e) => e.currentTarget.select()} />
          </Field>
        </>
      )}
    </div>
  );
}
