import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, fmtDate } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, ErrorBox, Field, KV, L, Modal, Notice, Page, Select, Table, Tabs, useAction, useLoad } from "../ui";
import { EXECUTION_POLICIES, ROLES, TASK_TYPES } from "./common";

export function ProjectsPage() {
  const { can } = useAuth();
  const list = useLoad(() => api.get("/projects"), []);
  const [open, setOpen] = useState(false);
  const [form, setForm] = useState({ key: "", name: "", description: "", environment: "DEV", tech: "" });
  const act = useAction();
  const nav = useNavigate();

  const create = async () => {
    const p = await act.run(() =>
      api.post("/projects", {
        key: form.key.toUpperCase(),
        name: form.name,
        description: form.description,
        environment: form.environment,
        tech_stack: form.tech.split(",").map((s) => s.trim()).filter(Boolean),
      }),
    );
    if (p) nav(`/projects/${p.id}`);
  };

  return (
    <Page title="Проекты" actions={can("can_manage_projects") && <button onClick={() => setOpen(true)}>Новый проект</button>}>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Проектов пока нет"
          columns={[
            { key: "key", title: "Ключ", render: (p: any) => <L to={`/projects/${p.id}`}>{p.key}</L> },
            { key: "name", title: "Название" },
            { key: "environment", title: "Среда" },
            { key: "status", title: "Статус", render: (p: any) => <Badge value={p.status} /> },
            { key: "kanban", title: "", render: (p: any) => <L to={`/projects/${p.id}/kanban`}>Kanban</L> },
          ]}
        />
      </Card>
      {open && (
        <Modal title="Новый проект" onClose={() => setOpen(false)}>
          <ErrorBox error={act.error} />
          <Field label="Ключ (2–10 латинских букв/цифр)">
            <input value={form.key} onChange={(e) => setForm({ ...form, key: e.target.value })} placeholder="CRM" />
          </Field>
          <Field label="Название">
            <input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />
          </Field>
          <Field label="Описание">
            <textarea value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
          </Field>
          <Field label="Среда">
            <Select value={form.environment} onChange={(v) => setForm({ ...form, environment: v })} options={["DEV", "STAGING", "PRODUCTION", "MIXED"]} />
          </Field>
          <Field label="Стек (через запятую)">
            <input value={form.tech} onChange={(e) => setForm({ ...form, tech: e.target.value })} placeholder="Go, PostgreSQL, React" />
          </Field>
          <button disabled={act.busy || !form.key || !form.name} onClick={create}>
            Создать
          </button>
        </Modal>
      )}
    </Page>
  );
}

export function ProjectPage() {
  const { id = "" } = useParams();
  const { can } = useAuth();
  const p = useLoad(() => api.get(`/projects/${id}`), [id]);
  const [tab, setTab] = useState("overview");
  if (p.error) return <ErrorBox error={p.error} />;
  if (!p.data) return null;
  const pr = p.data;
  return (
    <Page
      title={`${pr.key} — ${pr.name}`}
      actions={
        <>
          <L to={`/projects/${id}/kanban`}>Kanban</L>
        </>
      }
    >
      <Tabs
        active={tab}
        onChange={setTab}
        tabs={[
          { key: "overview", label: "Обзор" },
          { key: "members", label: "Участники" },
          { key: "settings", label: "Настройки" },
          { key: "policies", label: "Политики выполнения" },
        ]}
      />
      {tab === "overview" && (
        <Card>
          <KV
            items={[
              ["Описание", pr.description || "—"],
              ["Среда", pr.environment],
              ["Стек", (pr.tech_stack ?? []).join(", ") || "—"],
              ["Статус", <Badge value={pr.status} />],
              ["Создан", fmtDate(pr.created_at)],
            ]}
          />
          {can("can_manage_projects", id) && (
            <ArchiveButton id={id} archived={pr.status === "ARCHIVED"} onDone={p.reload} />
          )}
        </Card>
      )}
      {tab === "members" && <Members projectId={id} />}
      {tab === "settings" && <ProjectSettings projectId={id} />}
      {tab === "policies" && <Policies projectId={id} />}
    </Page>
  );
}

function ArchiveButton({ id, archived, onDone }: { id: string; archived: boolean; onDone: () => void }) {
  const act = useAction();
  return (
    <div className="actions" style={{ marginTop: 12 }}>
      <ErrorBox error={act.error} />
      <button
        className="secondary"
        disabled={act.busy}
        onClick={async () => {
          await act.run(() => api.post(`/projects/${id}/${archived ? "unarchive" : "archive"}`));
          onDone();
        }}
      >
        {archived ? "Восстановить из архива" : "Архивировать"}
      </button>
    </div>
  );
}

function Members({ projectId }: { projectId: string }) {
  const { can } = useAuth();
  const members = useLoad(() => api.get(`/projects/${projectId}/members`), [projectId]);
  const users = useLoad(() => (can("can_manage_users") ? api.get("/users?status=ACTIVE") : Promise.resolve({ items: [] })), []);
  const perms = useLoad(() => api.get("/permissions"), []);
  const [form, setForm] = useState({ user_id: "", project_role: "DEVELOPER" });
  const [edit, setEdit] = useState<any>(null);
  const act = useAction();
  const manage = can("can_manage_projects", projectId) || can("can_manage_users");

  return (
    <Card title="Участники проекта">
      <ErrorBox error={act.error || members.error} />
      <Notice text={act.notice} />
      <Table
        rows={members.data?.items}
        columns={[
          { key: "display_name", title: "Пользователь" },
          { key: "project_role", title: "Роль в проекте", render: (m: any) => <Badge value={m.project_role} /> },
          { key: "permissions", title: "Права", render: (m: any) => <span className="small">{(m.permissions ?? []).join(", ")}</span> },
          {
            key: "a",
            title: "",
            render: (m: any) =>
              manage && (
                <div className="actions">
                  <button className="ghost small" onClick={() => setEdit({ ...m, permissions: [...(m.permissions ?? [])] })}>
                    Права
                  </button>
                  <button
                    className="ghost small"
                    onClick={async () => {
                      await act.run(() => api.del(`/projects/${projectId}/members/${m.user_id}`), "Участник удалён");
                      members.reload();
                    }}
                  >
                    Удалить
                  </button>
                </div>
              ),
          },
        ]}
      />
      {manage && (
        <div className="row" style={{ marginTop: 12 }}>
          <Field label="Пользователь">
            <Select
              value={form.user_id}
              onChange={(v) => setForm({ ...form, user_id: v })}
              placeholder="— выберите —"
              options={(users.data?.items ?? []).map((u: any) => ({ value: u.id, label: `${u.display_name} (${u.role})` }))}
            />
          </Field>
          <Field label="Роль">
            <Select value={form.project_role} onChange={(v) => setForm({ ...form, project_role: v })} options={ROLES} />
          </Field>
          <button
            disabled={!form.user_id || act.busy}
            onClick={async () => {
              await act.run(() => api.post(`/projects/${projectId}/members`, form), "Участник добавлен");
              members.reload();
            }}
          >
            Добавить
          </button>
        </div>
      )}
      {edit && (
        <Modal title={`Права: ${edit.display_name}`} onClose={() => setEdit(null)}>
          <p className="muted small">Права проекта действуют только внутри этого проекта.</p>
          <div className="checks">
            {(perms.data?.permissions ?? [])
              .filter((p: any) => p.scope_kind !== "GLOBAL")
              .map((p: any) => (
                <label key={p.code} className="check" title={p.description}>
                  <input
                    type="checkbox"
                    checked={edit.permissions.includes(p.code)}
                    onChange={(e) =>
                      setEdit({ ...edit, permissions: e.target.checked ? [...edit.permissions, p.code] : edit.permissions.filter((x: string) => x !== p.code) })
                    }
                  />
                  {p.code}
                </label>
              ))}
          </div>
          <button
            disabled={act.busy}
            onClick={async () => {
              const r = await act.run(() => api.put(`/projects/${projectId}/members/${edit.user_id}/permissions`, { permissions: edit.permissions }), "Права сохранены");
              if (r !== undefined || !act.error) {
                setEdit(null);
                members.reload();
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

function ProjectSettings({ projectId }: { projectId: string }) {
  const s = useLoad(() => api.get(`/projects/${projectId}/settings`), [projectId]);
  const act = useAction();
  const [types, setTypes] = useState<string[] | null>(null);
  const [aiEnabled, setAiEnabled] = useState<boolean | null>(null);
  if (!s.data) return <ErrorBox error={s.error} />;
  const curTypes = types ?? s.data.spec_required_task_types ?? [];
  const curAI = aiEnabled ?? s.data.ai_enabled;
  return (
    <Card title="Настройки проекта">
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <Field label="Типы задач, требующие утверждённого заказчиком ТЗ">
        <div className="checks">
          {TASK_TYPES.map((t) => (
            <label key={t} className="check">
              <input type="checkbox" checked={curTypes.includes(t)} onChange={(e) => setTypes(e.target.checked ? [...curTypes, t] : curTypes.filter((x: string) => x !== t))} />
              {t}
            </label>
          ))}
        </div>
      </Field>
      <label className="check">
        <input type="checkbox" checked={curAI} onChange={(e) => setAiEnabled(e.target.checked)} />
        AI разрешён в этом проекте
      </label>
      <div className="actions">
        <button
          disabled={act.busy}
          onClick={async () => {
            const r = await act.run(
              () => api.put(`/projects/${projectId}/settings`, { spec_required_task_types: curTypes, ai_enabled: curAI, version: s.data.version }),
              "Настройки сохранены",
            );
            if (r) {
              setTypes(null);
              setAiEnabled(null);
              s.reload();
            }
          }}
        >
          Сохранить
        </button>
      </div>
    </Card>
  );
}

function Policies({ projectId }: { projectId: string }) {
  const { can } = useAuth();
  const pol = useLoad(() => api.get(`/projects/${projectId}/execution-policies`), [projectId]);
  const act = useAction();
  const manage = can("can_manage_projects", projectId);
  return (
    <Card title="Политики выполнения действий">
      <p className="muted small">По умолчанию: {pol.data?.default}. AI_EXECUTE для продакшн-действий всегда требует отдельного технического approval.</p>
      <ErrorBox error={act.error || pol.error} />
      <Table
        rows={pol.data?.items}
        rowKey={(r: any) => r.action_type}
        columns={[
          { key: "action_type", title: "Действие" },
          {
            key: "policy",
            title: "Политика",
            render: (r: any) =>
              manage ? (
                <Select
                  value={r.policy}
                  onChange={async (v) => {
                    await act.run(() => api.put(`/projects/${projectId}/execution-policies/${r.action_type}`, { policy: v }));
                    pol.reload();
                  }}
                  options={EXECUTION_POLICIES}
                />
              ) : (
                <Badge value={r.policy} />
              ),
          },
          { key: "updated_at", title: "Изменено", render: (r: any) => fmtDate(r.updated_at) },
        ]}
      />
    </Card>
  );
}

export function KanbanPage() {
  const { id = "" } = useParams();
  const board = useLoad(() => api.get(`/projects/${id}/kanban`), [id]);
  const project = useLoad(() => api.get(`/projects/${id}`), [id]);
  const act = useAction();
  const [reasonFor, setReasonFor] = useState<{ task: any; to: string } | null>(null);
  const [reason, setReason] = useState("");

  const move = async (task: any, to: string, why = "") => {
    await act.run(() => api.post(`/tasks/${task.id}/transitions`, { to, reason: why }));
    board.reload();
  };

  return (
    <Page title={`Kanban: ${project.data?.name ?? ""}`} actions={<L to={`/tasks?project_id=${id}`}>Список задач</L>}>
      <ErrorBox error={act.error || board.error} />
      <div className="kanban">
        {(board.data?.statuses ?? []).map((st: string) => (
          <div key={st} className="kanban-col">
            <div className="kanban-head">
              <Badge value={st} /> <span className="muted">{board.data.columns[st]?.length ?? 0}</span>
            </div>
            {(board.data.columns[st] ?? []).map(({ task, allowed_transitions }: any) => (
              <div key={task.id} className="kanban-card">
                <L to={`/tasks/${task.id}`}>{task.key}</L> <Badge value={task.priority} />
                <div>{task.title}</div>
                <div className="muted small">
                  {task.type}
                  {task.spec_required && !task.spec_approved && " · нужно утверждённое ТЗ"}
                </div>
                {allowed_transitions?.length > 0 && (
                  <select
                    value=""
                    onChange={(e) => {
                      const to = e.target.value;
                      if (to === "BLOCKED" || to === "CANCELLED") setReasonFor({ task, to });
                      else move(task, to);
                    }}
                  >
                    <option value="">Перевести…</option>
                    {allowed_transitions.map((t: string) => (
                      <option key={t} value={t}>
                        {t}
                      </option>
                    ))}
                  </select>
                )}
              </div>
            ))}
          </div>
        ))}
      </div>
      {reasonFor && (
        <Modal title={`${reasonFor.task.key} → ${reasonFor.to}`} onClose={() => setReasonFor(null)}>
          <Field label="Причина (обязательно)">
            <textarea value={reason} onChange={(e) => setReason(e.target.value)} />
          </Field>
          <button
            disabled={!reason.trim()}
            onClick={async () => {
              await move(reasonFor.task, reasonFor.to, reason);
              setReasonFor(null);
              setReason("");
            }}
          >
            Подтвердить
          </button>
        </Modal>
      )}
    </Page>
  );
}
