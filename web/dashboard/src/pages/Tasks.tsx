import { useState } from "react";
import { useNavigate, useParams, useSearchParams } from "react-router-dom";
import { api, fmtDate, newIdempotencyKey, qs } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, ErrorBox, Field, KV, L, Modal, Notice, Page, Select, Table, Tabs, useAction, useLoad } from "../ui";
import { PRIORITIES, ProjectPicker, TASK_STATUSES, TASK_TYPES } from "./common";
import { AIPanel } from "./AI";
import { Board } from "./Board";

export function TasksPage() {
  const [params] = useSearchParams();
  const [filter, setFilter] = useState({ project_id: params.get("project_id") ?? "", status: "", type: "", q: "", mine: false });
  const list = useLoad(() => api.get("/tasks" + qs({ ...filter, mine: filter.mine || undefined, limit: 200 })), [JSON.stringify(filter)]);
  const [open, setOpen] = useState(false);
  const { can } = useAuth();
  const [view, setView] = useState(localStorage.getItem("tasks-view") ?? "board");
  const show = (v: string) => {
    localStorage.setItem("tasks-view", v);
    setView(v);
    if (v === "board") setFilter({ ...filter, status: "" }); // the columns are the statuses
  };

  return (
    <Page title="Задачи" actions={
      <>
        <button className={view === "board" ? "" : "secondary"} onClick={() => show("board")}>Доска</button>
        <button className={view === "list" ? "" : "secondary"} onClick={() => show("list")}>Список</button>
        {can("can_create_tasks") && <button onClick={() => setOpen(true)}>Новая задача</button>}
      </>
    }>
      <div className="filters">
        <ProjectPicker value={filter.project_id} onChange={(v) => setFilter({ ...filter, project_id: v })} />
        {view === "list" && <Select value={filter.status} onChange={(v) => setFilter({ ...filter, status: v })} options={TASK_STATUSES} placeholder="Любой статус" />}
        <Select value={filter.type} onChange={(v) => setFilter({ ...filter, type: v })} options={TASK_TYPES} placeholder="Любой тип" />
        <input placeholder="Поиск" value={filter.q} onChange={(e) => setFilter({ ...filter, q: e.target.value })} />
        <label className="check">
          <input type="checkbox" checked={filter.mine} onChange={(e) => setFilter({ ...filter, mine: e.target.checked })} /> Мои
        </label>
      </div>
      <ErrorBox error={list.error} />
      {view === "board" ? (
        <>
          {list.data?.items?.length === 200 && <p className="muted small">Показаны 200 задач. Выберите проект, чтобы увидеть остальные.</p>}
          <Board tasks={list.data?.items ?? []} onChange={list.reload} />
        </>
      ) : (
        <Card>
          <TaskTable rows={list.data?.items} />
        </Card>
      )}
      {open && <NewTaskModal defaultProject={filter.project_id} onClose={() => setOpen(false)} />}
    </Page>
  );
}

export function TaskTable({ rows }: { rows?: any[] }) {
  return (
    <Table
      rows={rows}
      empty="Задач нет"
      columns={[
        { key: "key", title: "Ключ", render: (t: any) => <L to={`/tasks/${t.id}`}>{t.key}</L> },
        { key: "title", title: "Название" },
        { key: "type", title: "Тип" },
        { key: "priority", title: "P", render: (t: any) => <Badge value={t.priority} /> },
        { key: "status", title: "Статус", render: (t: any) => <Badge value={t.status} /> },
        { key: "spec", title: "ТЗ", render: (t: any) => (t.spec_required ? (t.spec_approved ? <Badge value="APPROVED" /> : <Badge value="PENDING" title="Нужно утверждённое заказчиком ТЗ" />) : "—") },
        { key: "assignee_name", title: "Исполнитель", render: (t: any) => t.assignee_name ?? "—" },
        { key: "updated_at", title: "Обновлена", render: (t: any) => fmtDate(t.updated_at) },
      ]}
    />
  );
}

function NewTaskModal({ defaultProject, onClose }: { defaultProject: string; onClose: () => void }) {
  const [form, setForm] = useState({ project_id: defaultProject, title: "", description: "", type: "BUG", priority: "P3" });
  const [key] = useState(newIdempotencyKey());
  const [dups, setDups] = useState<any[] | null>(null);
  const act = useAction();
  const nav = useNavigate();
  const submit = async () => {
    const r = await act.run(() => api.post("/tasks", form, { "Idempotency-Key": key }));
    if (r) {
      if (r.possible_duplicates?.length) {
        setDups(r.possible_duplicates);
        setTimeout(() => nav(`/tasks/${r.task.id}`), 2500);
      } else nav(`/tasks/${r.task.id}`);
    }
  };
  return (
    <Modal title="Новая задача" onClose={onClose}>
      <ErrorBox error={act.error} />
      {dups && (
        <div className="alert warn">
          Задача создана. Возможные дубликаты: {dups.map((d) => `${d.key} «${d.title}»`).join(", ")}
        </div>
      )}
      <Field label="Проект">
        <ProjectPicker value={form.project_id} onChange={(v) => setForm({ ...form, project_id: v })} allowAll={false} />
      </Field>
      <Field label="Название">
        <input value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} />
      </Field>
      <Field label="Описание">
        <textarea value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
      </Field>
      <div className="row">
        <Field label="Тип">
          <Select value={form.type} onChange={(v) => setForm({ ...form, type: v })} options={TASK_TYPES} />
        </Field>
        <Field label="Приоритет">
          <Select value={form.priority} onChange={(v) => setForm({ ...form, priority: v })} options={PRIORITIES} />
        </Field>
      </div>
      <p className="muted small">Внутренней задаче ТЗ не нужно. Если к задаче привязано ТЗ или она из обращения заказчика, нужно утверждение заказчика.</p>
      <button disabled={act.busy || !form.project_id || !form.title.trim()} onClick={submit}>
        Создать
      </button>
    </Modal>
  );
}

/** Screenshots of the task. After it is closed they stay for 10 days and are then deleted. */
function Pictures({ taskId, status }: { taskId: string; status: string }) {
  const list = useLoad(() => api.get(`/tasks/${taskId}/images`), [taskId, status]);
  const images: any[] = list.data ?? [];
  if (!images.length) return null;
  const deleteAt = images[0].delete_at;
  return (
    <Card title="Скриншоты">
      <div className="section-body">
        {deleteAt && <p className="muted">В архиве, будут удалены {fmtDate(deleteAt)}</p>}
        {images.map((i) => (
          <a key={i.id} href={`/api/v1/tasks/${taskId}/images/${i.id}`} target="_blank" rel="noreferrer">
            <img src={`/api/v1/tasks/${taskId}/images/${i.id}`} alt="Скриншот" style={{ maxWidth: "100%", maxHeight: 240, marginRight: 8 }} />
          </a>
        ))}
      </div>
    </Card>
  );
}

export function TaskPage() {
  const { id = "" } = useParams();
  const { me } = useAuth();
  const t = useLoad(() => api.get(`/tasks/${id}`), [id]);
  const [tab, setTab] = useState("details");
  const act = useAction();
  const [trans, setTrans] = useState<{ to: string; reason: string } | null>(null);
  const [edit, setEdit] = useState<any>(null);
  const [emergency, setEmergency] = useState(false);

  if (t.error) return <ErrorBox error={t.error} />;
  if (!t.data) return null;
  const task = t.data.task;

  const doTransition = async (to: string, reason = "") => {
    const r = await act.run(() => api.post(`/tasks/${id}/transitions`, { to, reason }), `Статус: ${to}`);
    if (r) {
      setTrans(null);
      t.reload();
    }
  };

  return (
    <Page
      title={
        <>
          {task.key} <span className="muted">{task.title}</span>
        </>
      }
      actions={
        <>
          <select
            value=""
            onChange={(e) => {
              const to = e.target.value;
              if (to === "BLOCKED" || to === "CANCELLED") setTrans({ to, reason: "" });
              else if (to) doTransition(to);
            }}
          >
            <option value="">Сменить статус…</option>
            {TASK_STATUSES.filter((s) => s !== task.status).map((s) => (
              <option key={s} value={s}>
                {s}
              </option>
            ))}
          </select>
          <button className="secondary" onClick={() => setEdit({ title: task.title, description: task.description ?? "", priority: task.priority, type: task.type, git_branch: task.git_branch ?? "", pull_request_url: task.pull_request_url ?? "" })}>
            Изменить
          </button>
        </>
      }
    >
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      {task.spec_required && !task.spec_approved && (
        <div className="alert warn">
          Задаче нужно ТЗ, утверждённое заказчиком, до перевода в READY / IN_PROGRESS.
          {task.specification_id ? (
            <>
              {" "}
              <L to={`/specifications/${task.specification_id}`}>Открыть ТЗ</L>
            </>
          ) : (
            " ТЗ ещё не привязано."
          )}
          {me?.is_owner && !task.emergency_authorization_id && (
            <>
              {" "}
              <button className="ghost small" onClick={() => setEmergency(true)}>
                Аварийная авторизация (инцидент)
              </button>
            </>
          )}
        </div>
      )}
      <Tabs
        active={tab}
        onChange={setTab}
        tabs={[
          { key: "details", label: "Детали" },
          { key: "comments", label: "Комментарии" },
          { key: "history", label: "История" },
          { key: "ai", label: "AI" },
        ]}
      />
      {tab === "details" && (
        <div className="grid two">
          <Card title="Свойства">
            <KV
              items={[
                ["Статус", <Badge value={task.status} />],
                ["Тип", task.type],
                ["Приоритет", <Badge value={task.priority} />],
                ["Проект", task.project_key],
                ["Автор", task.creator_name],
                ["Исполнитель", <Assign task={task} onDone={t.reload} />],
                ["Режим выполнения", task.execution_mode],
                ["ТЗ", task.specification_id ? <L to={`/specifications/${task.specification_id}`}>{task.spec_approved ? "утверждено" : "не утверждено"}</L> : <LinkSpec taskId={id} projectId={task.project_id} onDone={t.reload} />],
                ["Расследование", task.investigation_id ? <L to={`/investigations/${task.investigation_id}`}>открыть</L> : "—"],
                ["Ветка / PR", [task.git_branch, task.pull_request_url].filter(Boolean).join(" · ") || "—"],
                ["Создана", fmtDate(task.created_at)],
                ["Источник", task.source_channel],
              ]}
            />
          </Card>
          <Card title="Описание">
            <div className="section-body">{task.description || <span className="muted">нет описания</span>}</div>
          </Card>
          <Pictures taskId={id} status={task.status} />
          <Checklist taskId={id} items={t.data.checklist ?? []} onDone={t.reload} />
          <Card title="Зависимости">
            <Table
              rows={t.data.dependencies ?? []}
              rowKey={(d: any) => d.task_id}
              empty="Нет зависимостей"
              columns={[
                { key: "key", title: "Задача", render: (d: any) => <L to={`/tasks/${d.task_id}`}>{d.key}</L> },
                { key: "title", title: "Название" },
                { key: "kind", title: "Связь" },
                { key: "status", title: "Статус", render: (d: any) => <Badge value={d.status} /> },
              ]}
            />
          </Card>
        </div>
      )}
      {tab === "comments" && <Comments taskId={id} />}
      {tab === "history" && <TaskHistory taskId={id} />}
      {tab === "ai" && <AIPanel subjectType="TASK" subjectId={id} operations={["TASK_CLASSIFICATION", "CODEBASE_ANALYSIS", "CODE_REVIEW", "COMPLEX_ARCHITECTURE_ANALYSIS", "GENERAL_CONSULTATION"]} />}

      {trans && (
        <Modal title={`Перевод в ${trans.to}`} onClose={() => setTrans(null)}>
          <Field label="Причина (обязательно)">
            <textarea value={trans.reason} onChange={(e) => setTrans({ ...trans, reason: e.target.value })} />
          </Field>
          <button disabled={!trans.reason.trim() || act.busy} onClick={() => doTransition(trans.to, trans.reason)}>
            Подтвердить
          </button>
        </Modal>
      )}
      {edit && (
        <Modal title="Изменить задачу" onClose={() => setEdit(null)}>
          <Field label="Название">
            <input value={edit.title} onChange={(e) => setEdit({ ...edit, title: e.target.value })} />
          </Field>
          <Field label="Описание">
            <textarea value={edit.description} onChange={(e) => setEdit({ ...edit, description: e.target.value })} />
          </Field>
          <div className="row">
            <Field label="Тип">
              <Select value={edit.type} onChange={(v) => setEdit({ ...edit, type: v })} options={TASK_TYPES} />
            </Field>
            <Field label="Приоритет">
              <Select value={edit.priority} onChange={(v) => setEdit({ ...edit, priority: v })} options={PRIORITIES} />
            </Field>
          </div>
          <Field label="Git-ветка">
            <input value={edit.git_branch} onChange={(e) => setEdit({ ...edit, git_branch: e.target.value })} />
          </Field>
          <Field label="Pull request URL">
            <input value={edit.pull_request_url} onChange={(e) => setEdit({ ...edit, pull_request_url: e.target.value })} />
          </Field>
          <button
            disabled={act.busy}
            onClick={async () => {
              const r = await act.run(() => api.patch(`/tasks/${id}`, { ...edit, version: task.version }), "Сохранено");
              if (r) {
                setEdit(null);
                t.reload();
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
      {emergency && <EmergencyModal taskId={id} onClose={() => setEmergency(false)} onDone={t.reload} />}
    </Page>
  );
}

function Assign({ task, onDone }: { task: any; onDone: () => void }) {
  const dir = useLoad(() => api.get(`/users/directory?project_id=${task.project_id}`), [task.project_id]);
  const act = useAction();
  return (
    <>
      <Select
        value={task.assignee_id ?? ""}
        placeholder="— не назначен —"
        onChange={async (v) => {
          await act.run(() => api.post(`/tasks/${task.id}/assign`, { assignee_id: v || null }));
          onDone();
        }}
        options={(dir.data?.items ?? []).map((u: any) => ({ value: u.id, label: u.display_name }))}
      />
      <ErrorBox error={act.error} />
    </>
  );
}

function LinkSpec({ taskId, projectId, onDone }: { taskId: string; projectId: string; onDone: () => void }) {
  const specs = useLoad(() => api.get(`/specifications?project_id=${projectId}&limit=200`), [projectId]);
  const act = useAction();
  return (
    <>
      <Select
        value=""
        placeholder="Привязать ТЗ…"
        onChange={async (v) => {
          if (!v) return;
          await act.run(() => api.post(`/tasks/${taskId}/link-specification`, { specification_id: v }));
          onDone();
        }}
        options={(specs.data?.items ?? []).map((s: any) => ({ value: s.id, label: `${s.key} ${s.title} (${s.status})` }))}
      />
      <ErrorBox error={act.error} />
    </>
  );
}

function Checklist({ taskId, items, onDone }: { taskId: string; items: any[]; onDone: () => void }) {
  const [text, setText] = useState("");
  const act = useAction();
  const save = async (next: any[]) => {
    await act.run(() => api.put(`/tasks/${taskId}/checklist`, { items: next.map((x, i) => ({ position: i, text: x.text, is_done: x.is_done })) }));
    onDone();
  };
  return (
    <Card title="Чек-лист">
      <ErrorBox error={act.error} />
      {items.map((it, i) => (
        <label key={it.id ?? i} className="check">
          <input type="checkbox" checked={it.is_done} onChange={(e) => save(items.map((x, j) => (j === i ? { ...x, is_done: e.target.checked } : x)))} />
          {it.text}
          <button className="ghost small" onClick={() => save(items.filter((_, j) => j !== i))}>
            ✕
          </button>
        </label>
      ))}
      <div className="row">
        <input value={text} onChange={(e) => setText(e.target.value)} placeholder="Новый пункт" />
        <button
          className="secondary"
          disabled={!text.trim()}
          onClick={async () => {
            await save([...items, { text, is_done: false }]);
            setText("");
          }}
        >
          Добавить
        </button>
      </div>
    </Card>
  );
}

function Comments({ taskId }: { taskId: string }) {
  const list = useLoad(() => api.get(`/tasks/${taskId}/comments`), [taskId]);
  const [body, setBody] = useState("");
  const act = useAction();
  return (
    <Card title="Комментарии">
      <ErrorBox error={act.error || list.error} />
      <div className="timeline">
        {(list.data?.items ?? []).map((c: any) => (
          <div key={c.id} className="timeline-item">
            <div className="muted small">
              {c.author_name} · {fmtDate(c.created_at)}
            </div>
            <div className="section-body">{c.body}</div>
          </div>
        ))}
      </div>
      <Field label="Новый комментарий">
        <textarea value={body} onChange={(e) => setBody(e.target.value)} />
      </Field>
      <button
        disabled={!body.trim() || act.busy}
        onClick={async () => {
          const r = await act.run(() => api.post(`/tasks/${taskId}/comments`, { body }));
          if (r) {
            setBody("");
            list.reload();
          }
        }}
      >
        Отправить
      </button>
    </Card>
  );
}

function TaskHistory({ taskId }: { taskId: string }) {
  const ev = useLoad(() => api.get(`/tasks/${taskId}/events`), [taskId]);
  return (
    <Card title="История изменений">
      <Table
        rows={ev.data?.items}
        columns={[
          { key: "occurred_at", title: "Когда", render: (e: any) => fmtDate(e.occurred_at) },
          { key: "event_type", title: "Событие" },
          { key: "actor_name", title: "Кто", render: (e: any) => e.actor_name ?? e.actor_kind },
          { key: "change", title: "Изменение", render: (e: any) => [e.from_value, e.to_value].filter(Boolean).join(" → ") || "—" },
          { key: "reason", title: "Причина", render: (e: any) => e.reason ?? "—" },
        ]}
      />
    </Card>
  );
}

function EmergencyModal({ taskId, onClose, onDone }: { taskId: string; onClose: () => void; onDone: () => void }) {
  const [form, setForm] = useState({ incident_reference: "", justification: "", hours: 24 });
  const act = useAction();
  return (
    <Modal title="Аварийная авторизация" onClose={onClose}>
      <p className="muted small">
        Только для инцидентов. Разрешает работу до утверждения ТЗ; после этого обязательно ретроспективное ТЗ (POST_INCIDENT) и согласование заказчиком. Действие пишется в аудит.
      </p>
      <ErrorBox error={act.error} />
      <Field label="Ссылка на инцидент">
        <input value={form.incident_reference} onChange={(e) => setForm({ ...form, incident_reference: e.target.value })} />
      </Field>
      <Field label="Обоснование">
        <textarea value={form.justification} onChange={(e) => setForm({ ...form, justification: e.target.value })} />
      </Field>
      <Field label="Срок действия, часов">
        <input type="number" min={1} max={168} value={form.hours} onChange={(e) => setForm({ ...form, hours: Number(e.target.value) })} />
      </Field>
      <button
        disabled={act.busy || !form.incident_reference || !form.justification}
        onClick={async () => {
          const r = await act.run(() =>
            api.post(`/tasks/${taskId}/emergency-authorization`, {
              incident_reference: form.incident_reference,
              justification: form.justification,
              expires_at: new Date(Date.now() + form.hours * 3600_000).toISOString(),
            }),
          );
          if (r) {
            onClose();
            onDone();
          }
        }}
      >
        Авторизовать
      </button>
    </Modal>
  );
}
