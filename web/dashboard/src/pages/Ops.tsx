import { useState } from "react";
import { useParams } from "react-router-dom";
import { api, fmtDate, qs } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, ErrorBox, Field, JsonView, KV, L, Modal, Notice, Page, Select, Table, useAction, useLoad } from "../ui";
import { CHANGE_TRANSITIONS, CHANGE_TYPES, ProjectPicker, RISK_LEVELS } from "./common";

export function ChangesPage() {
  const [f, setF] = useState({ project_id: "", status: "" });
  const list = useLoad(() => api.get("/changes" + qs({ ...f, limit: 200 })), [JSON.stringify(f)]);
  const [open, setOpen] = useState(false);
  const [sel, setSel] = useState<string | null>(null);
  return (
    <Page title="Журнал изменений" actions={<button onClick={() => setOpen(true)}>Зарегистрировать изменение</button>}>
      <div className="filters">
        <ProjectPicker value={f.project_id} onChange={(v) => setF({ ...f, project_id: v })} />
        <Select value={f.status} onChange={(v) => setF({ ...f, status: v })} options={Object.keys(CHANGE_TRANSITIONS).concat(["REJECTED", "REVERTED"])} placeholder="Любой статус" />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Изменений нет"
          columns={[
            { key: "key", title: "Ключ", render: (c: any) => <a href="#" onClick={(e) => { e.preventDefault(); setSel(c.id); }}>{c.key}</a> },
            { key: "task_key", title: "Задача", render: (c: any) => (c.task_id ? <L to={`/tasks/${c.task_id}`}>{c.task_key}</L> : "—") },
            { key: "change_type", title: "Тип" },
            { key: "description", title: "Описание" },
            { key: "risk_level", title: "Риск", render: (c: any) => <Badge value={c.risk_level} /> },
            { key: "author_name", title: "Автор", render: (c: any) => c.author_name ?? c.author_kind },
            { key: "status", title: "Статус", render: (c: any) => <Badge value={c.status} /> },
            { key: "created_at", title: "Когда", render: (c: any) => fmtDate(c.created_at) },
          ]}
        />
      </Card>
      {open && <NewChange onClose={() => setOpen(false)} onDone={list.reload} />}
      {sel && <ChangeModal id={sel} onClose={() => { setSel(null); list.reload(); }} />}
    </Page>
  );
}

function NewChange({ onClose, onDone }: { onClose: () => void; onDone: () => void }) {
  const [form, setForm] = useState({ task_key: "", change_type: "CODE_CHANGE", description: "", reason: "", files: "", diff: "", commit_sha: "", risk_level: "LOW" });
  const act = useAction();
  return (
    <Modal title="Новое изменение" onClose={onClose}>
      <ErrorBox error={act.error} />
      <Field label="Ключ задачи (например CRM-12)">
        <input value={form.task_key} onChange={(e) => setForm({ ...form, task_key: e.target.value.toUpperCase() })} />
      </Field>
      <div className="row">
        <Field label="Тип">
          <Select value={form.change_type} onChange={(v) => setForm({ ...form, change_type: v })} options={CHANGE_TYPES} />
        </Field>
        <Field label="Риск">
          <Select value={form.risk_level} onChange={(v) => setForm({ ...form, risk_level: v })} options={RISK_LEVELS} />
        </Field>
      </div>
      <Field label="Что меняется">
        <textarea value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
      </Field>
      <Field label="Зачем">
        <textarea value={form.reason} onChange={(e) => setForm({ ...form, reason: e.target.value })} />
      </Field>
      <Field label="Файлы (по одному на строку)">
        <textarea value={form.files} onChange={(e) => setForm({ ...form, files: e.target.value })} />
      </Field>
      <Field label="Diff">
        <textarea className="mono" value={form.diff} onChange={(e) => setForm({ ...form, diff: e.target.value })} />
      </Field>
      <Field label="Commit SHA">
        <input value={form.commit_sha} onChange={(e) => setForm({ ...form, commit_sha: e.target.value })} />
      </Field>
      <button
        disabled={act.busy || !form.task_key || !form.description}
        onClick={async () => {
          const r = await act.run(async () => {
            const t = await api.get(`/tasks?key=${encodeURIComponent(form.task_key)}`);
            const task = t.items?.[0];
            if (!task) throw new Error("Задача не найдена");
            return api.post("/changes", {
              task_id: task.id,
              change_type: form.change_type,
              description: form.description,
              reason: form.reason,
              risk_level: form.risk_level,
              diff: form.diff || null,
              commit_sha: form.commit_sha || null,
              affected_files: form.files.split("\n").map((s) => s.trim()).filter(Boolean).map((path) => ({ path, operation: "MODIFY" })),
            });
          });
          if (r) {
            onClose();
            onDone();
          }
        }}
      >
        Создать
      </button>
    </Modal>
  );
}

function ChangeModal({ id, onClose }: { id: string; onClose: () => void }) {
  const c = useLoad(() => api.get(`/changes/${id}`), [id]);
  const act = useAction();
  const [to, setTo] = useState("");
  const [verification, setVerification] = useState("");
  if (!c.data) return null;
  const ch = c.data;
  return (
    <Modal title={`${ch.key}: ${ch.description}`} onClose={onClose}>
      <ErrorBox error={act.error || c.error} />
      <Notice text={act.notice} />
      <KV
        items={[
          ["Статус", <Badge value={ch.status} />],
          ["Тип", ch.change_type],
          ["Риск", <Badge value={ch.risk_level} />],
          ["Причина", ch.reason ?? "—"],
          ["Commit", ch.commit_sha ?? "—"],
          ["Approval", ch.approval_id ? <L to={`/approvals/${ch.approval_id}`}>открыть</L> : "—"],
        ]}
      />
      {ch.files?.length > 0 && (
        <>
          <h3>Файлы</h3>
          <ul>{ch.files.map((f: any) => <li key={f.path} className="mono small">{f.operation} {f.path}</li>)}</ul>
        </>
      )}
      {ch.diff && <pre className="diff">{ch.diff}</pre>}
      {ch.verification_results && <JsonView value={ch.verification_results} />}
      <div className="row">
        {(ch.status === "PROPOSED" || ch.status === "FAILED") && ch.risk_level !== "LOW" && !ch.approval_id && (
          <button
            className="secondary"
            onClick={async () => {
              await act.run(() => api.post(`/changes/${id}/request-approval`), "Запрошен технический approval");
              c.reload();
            }}
          >
            Запросить approval
          </button>
        )}
        <Select value={to} onChange={setTo} options={CHANGE_TRANSITIONS[ch.status] ?? []} placeholder="Новый статус…" />
        <input placeholder="Результат проверки" value={verification} onChange={(e) => setVerification(e.target.value)} />
        <button
          disabled={!to}
          onClick={async () => {
            await act.run(() => api.post(`/changes/${id}/transitions`, { status: to, verification_results: verification ? { note: verification } : undefined }), "Статус обновлён");
            setTo("");
            c.reload();
          }}
        >
          Применить
        </button>
      </div>
      <p className="muted small">Изменения с риском выше LOW нельзя завершить без утверждённого технического approval.</p>
    </Modal>
  );
}

export function ApprovalsPage() {
  const [status, setStatus] = useState("PENDING");
  const list = useLoad(() => api.get("/approvals" + qs({ status, limit: 200 })), [status]);
  return (
    <Page title="Технические approvals">
      <p className="muted small">Это подтверждения рискованных технических действий (миграции, деплой, DevOps). Они не связаны с утверждением ТЗ заказчиком.</p>
      <div className="filters">
        <Select value={status} onChange={setStatus} options={["PENDING", "APPROVED", "REJECTED", "EXPIRED", "CONSUMED", "INVALIDATED"]} placeholder="Все" />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Нет запросов"
          columns={[
            { key: "summary", title: "Действие", render: (a: any) => <L to={`/approvals/${a.id}`}>{a.summary}</L> },
            { key: "action_type", title: "Тип" },
            { key: "risk_level", title: "Риск", render: (a: any) => <Badge value={a.risk_level} /> },
            { key: "requested_by_name", title: "Запросил" },
            { key: "status", title: "Статус", render: (a: any) => <Badge value={a.status} /> },
            { key: "expires_at", title: "Истекает", render: (a: any) => fmtDate(a.expires_at) },
          ]}
        />
      </Card>
    </Page>
  );
}

export function ApprovalPage() {
  const { id = "" } = useParams();
  const a = useLoad(() => api.get(`/approvals/${id}`), [id]);
  const act = useAction();
  const [comment, setComment] = useState("");
  if (a.error) return <ErrorBox error={a.error} />;
  if (!a.data) return null;
  const ap = a.data;
  const decide = async (approve: boolean) => {
    const r = await act.run(() => api.post(`/approvals/${id}/${approve ? "approve" : "reject"}`, { payload_hash: ap.payload_hash, comment }), approve ? "Одобрено" : "Отклонено");
    if (r) a.reload();
  };
  return (
    <Page title={`Approval: ${ap.summary}`}>
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <Card>
        <KV
          items={[
            ["Статус", <Badge value={ap.status} />],
            ["Действие", ap.action_type],
            ["Риск", <Badge value={ap.risk_level} />],
            ["Запросил", ap.requested_by_name],
            ["Нужно право", ap.required_approver_permission],
            ["Независимый approver", ap.requires_independent_approver ? "да (нельзя одобрить свой запрос)" : "нет"],
            ["Хэш payload", <span className="mono small">{ap.payload_hash}</span>],
            ["Истекает", fmtDate(ap.expires_at)],
            ["Решение", ap.decided_at ? `${fmtDate(ap.decided_at)} — ${ap.decision_comment ?? ""}` : "—"],
          ]}
        />
        <h3>Что именно будет выполнено</h3>
        <JsonView value={ap.payload} />
        {ap.status === "PENDING" && (
          <>
            <Field label="Комментарий">
              <textarea value={comment} onChange={(e) => setComment(e.target.value)} />
            </Field>
            <div className="actions">
              <button disabled={act.busy} onClick={() => decide(true)}>
                Одобрить
              </button>
              <button className="danger" disabled={act.busy} onClick={() => decide(false)}>
                Отклонить
              </button>
            </div>
            <p className="muted small">Одобрение привязано к хэшу payload: если действие изменится, approval станет недействительным.</p>
          </>
        )}
      </Card>
    </Page>
  );
}

export function DevOpsPage() {
  const { can } = useAuth();
  const diag = useLoad(() => (can("can_manage_servers") ? api.get("/devops/diagnostics") : Promise.resolve(null)), []);
  const cmds = useLoad(() => api.get("/devops/commands"), []);
  const execs = useLoad(() => api.get("/devops/executions?limit=50"), []);
  const act = useAction();
  const [run, setRun] = useState<any>(null);
  const [out, setOut] = useState<any>(null);
  return (
    <Page title="DevOps">
      <ErrorBox error={act.error || diag.error} />
      <Notice text={act.notice} />
      {diag.data && (
        <Card title="Диагностика сервера (read-only)" actions={<button className="ghost small" onClick={diag.reload}>Обновить</button>}>
          <JsonView value={diag.data} />
        </Card>
      )}
      <Card title="Разрешённые команды (allowlist)">
        <Table
          rows={cmds.data?.items}
          columns={[
            { key: "id", title: "Команда", render: (c: any) => <span className="mono">{c.id}</span> },
            { key: "description", title: "Описание" },
            { key: "mutating", title: "Изменяет систему", render: (c: any) => (c.mutating ? "да — нужен approval" : "нет") },
            { key: "risk_level", title: "Риск", render: (c: any) => <Badge value={c.risk_level} /> },
            { key: "r", title: "", render: (c: any) => <button className="small" onClick={() => setRun({ cmd: c, args: {} as Record<string, string>, approval_id: "" })}>Выполнить</button> },
          ]}
        />
        <p className="muted small">Произвольные shell-команды запрещены. Выполняются только команды из списка, с проверкой аргументов, таймаутом и записью в аудит.</p>
      </Card>
      <Card title="История выполнения">
        <Table
          rows={execs.data?.items}
          columns={[
            { key: "command_id", title: "Команда", render: (e: any) => <a href="#" onClick={(ev) => { ev.preventDefault(); setOut(e); }}>{e.command_id}</a> },
            { key: "status", title: "Статус", render: (e: any) => <Badge value={e.status} /> },
            { key: "exit_code", title: "Код", render: (e: any) => e.exit_code ?? "—" },
            { key: "started_at", title: "Начало", render: (e: any) => fmtDate(e.started_at) },
            { key: "finished_at", title: "Конец", render: (e: any) => fmtDate(e.finished_at) },
          ]}
        />
      </Card>
      {run && (
        <Modal title={`Выполнить ${run.cmd.id}`} onClose={() => setRun(null)}>
          {(run.cmd.args ?? []).map((a: any) => (
            <Field key={a.name} label={`${a.name}${a.required ? " *" : ""} (${a.kind})`}>
              <input value={run.args[a.name] ?? ""} onChange={(e) => setRun({ ...run, args: { ...run.args, [a.name]: e.target.value } })} />
            </Field>
          ))}
          {run.cmd.mutating && (
            <Field label="ID одобренного approval" hint="Первый запуск создаст запрос на approval. После одобрения укажите его ID и запустите снова.">
              <input value={run.approval_id} onChange={(e) => setRun({ ...run, approval_id: e.target.value })} />
            </Field>
          )}
          <button
            disabled={act.busy}
            onClick={async () => {
              const r = await act.run(() => api.post(`/devops/commands/${run.cmd.id}/run`, { args: run.args, approval_id: run.approval_id || null }));
              if (r) {
                setRun(null);
                execs.reload();
                if (r.execution) setOut(r.execution);
                else if (r.approval) act.run(async () => r, `Создан запрос на approval ${r.approval.id}. Дождитесь одобрения.`);
              }
            }}
          >
            Запустить
          </button>
        </Modal>
      )}
      {out && (
        <Modal title={`${out.command_id} — ${out.status}`} onClose={() => setOut(null)}>
          <h3>stdout</h3>
          <pre className="json">{out.stdout || "—"}</pre>
          <h3>stderr</h3>
          <pre className="json">{out.stderr || "—"}</pre>
        </Modal>
      )}
    </Page>
  );
}
