import { useEffect, useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, fmtDate, qs } from "../api";
import { Badge, Card, ErrorBox, Field, KV, L, Modal, Notice, Page, Select, Table, Tabs, useAction, useLoad } from "../ui";
import { ProjectPicker, SPEC_STATUSES, SPEC_TYPES, download } from "./common";
import { AIPanel } from "./AI";

const MANUAL: Record<string, string[]> = {
  DRAFT: ["ANALYSIS", "CLARIFICATION", "INTERNAL_REVIEW"],
  ANALYSIS: ["DRAFT", "CLARIFICATION", "INTERNAL_REVIEW"],
  CLARIFICATION: ["DRAFT", "ANALYSIS", "INTERNAL_REVIEW"],
  INTERNAL_REVIEW: ["DRAFT"],
};

export function SpecsPage() {
  const [f, setF] = useState({ project_id: "", status: "", q: "" });
  const list = useLoad(() => api.get("/specifications" + qs({ ...f, limit: 200 })), [JSON.stringify(f)]);
  const [open, setOpen] = useState(false);
  return (
    <Page title="Технические задания" actions={<button onClick={() => setOpen(true)}>Новое ТЗ</button>}>
      <div className="filters">
        <ProjectPicker value={f.project_id} onChange={(v) => setF({ ...f, project_id: v })} />
        <Select value={f.status} onChange={(v) => setF({ ...f, status: v })} options={SPEC_STATUSES} placeholder="Любой статус" />
        <input placeholder="Поиск" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="ТЗ нет"
          columns={[
            { key: "key", title: "Ключ", render: (s: any) => <L to={`/specifications/${s.id}`}>{s.key}</L> },
            { key: "title", title: "Название" },
            { key: "spec_type", title: "Тип" },
            { key: "current_version_number", title: "Версия", render: (s: any) => `v${s.current_version_number ?? "—"}` },
            { key: "status", title: "Статус", render: (s: any) => <Badge value={s.status} /> },
            { key: "approved", title: "Утверждена", render: (s: any) => (s.approved_version_id ? "да" : "—") },
            { key: "updated_at", title: "Обновлено", render: (s: any) => fmtDate(s.updated_at) },
          ]}
        />
      </Card>
      {open && <NewSpec onClose={() => setOpen(false)} defaultProject={f.project_id} />}
    </Page>
  );
}

function NewSpec({ onClose, defaultProject }: { onClose: () => void; defaultProject: string }) {
  const [form, setForm] = useState({ project_id: defaultProject, title: "", spec_type: "FEATURE" });
  const act = useAction();
  const nav = useNavigate();
  return (
    <Modal title="Новое ТЗ" onClose={onClose}>
      <ErrorBox error={act.error} />
      <Field label="Проект">
        <ProjectPicker value={form.project_id} onChange={(v) => setForm({ ...form, project_id: v })} allowAll={false} />
      </Field>
      <Field label="Название">
        <input value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} />
      </Field>
      <Field label="Тип (определяет шаблон разделов)">
        <Select value={form.spec_type} onChange={(v) => setForm({ ...form, spec_type: v })} options={SPEC_TYPES} />
      </Field>
      <button
        disabled={act.busy || !form.project_id || !form.title.trim()}
        onClick={async () => {
          const r = await act.run(() => api.post("/specifications", form));
          if (r) nav(`/specifications/${r.id}`);
        }}
      >
        Создать
      </button>
    </Modal>
  );
}

export function SpecPage() {
  const { id = "" } = useParams();
  const d = useLoad(() => api.get(`/specifications/${id}`), [id]);
  const [versionId, setVersionId] = useState("");
  const [tab, setTab] = useState("content");
  const act = useAction();

  useEffect(() => {
    if (d.data && !versionId) setVersionId(d.data.specification.current_version_id ?? "");
  }, [d.data, versionId]);

  const v = useLoad(() => (versionId ? api.get(`/specifications/${id}/versions/${versionId}`) : Promise.resolve(null)), [id, versionId]);

  if (d.error) return <ErrorBox error={d.error} />;
  if (!d.data) return null;
  const spec = d.data.specification;
  const versions: any[] = d.data.versions ?? [];
  const ver = v.data?.version;
  const reload = () => {
    d.reload();
    v.reload();
  };

  return (
    <Page
      title={
        <>
          {spec.key} <span className="muted">{spec.title}</span>
        </>
      }
      actions={
        <>
          <Select value={versionId} onChange={setVersionId} options={versions.map((x) => ({ value: x.id, label: `v${x.version_number} · ${x.status}` }))} />
          {ver && (
            <button className="ghost" onClick={() => download(`/specifications/${id}/versions/${ver.id}/export`)}>
              Экспорт .md
            </button>
          )}
        </>
      }
    >
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <div className="grid stats">
        <KV
          items={[
            ["Статус ТЗ", <Badge value={spec.status} />],
            ["Тип", spec.spec_type],
            ["Текущая версия", `v${spec.current_version_number ?? "—"}`],
            ["Утверждённая версия", spec.approved_version_id ? `v${versions.find((x) => x.id === spec.approved_version_id)?.version_number ?? "?"}` : "нет"],
            ["Обращение", spec.request_id ? <L to={`/requests/${spec.request_id}`}>открыть</L> : "—"],
            ["Задача", spec.task_id ? <L to={`/tasks/${spec.task_id}`}>открыть</L> : "—"],
          ]}
        />
      </div>
      {ver && (
        <>
          <VersionBar spec={spec} ver={ver} hashOK={v.data?.hash_verified} act={act} onChange={reload} onNewVersion={(nv: any) => { setVersionId(nv.id); d.reload(); }} />
          <Tabs
            active={tab}
            onChange={setTab}
            tabs={[
              { key: "content", label: "Разделы" },
              { key: "review", label: "Внутренний review" },
              { key: "clar", label: "Уточнения" },
              { key: "customer", label: "Согласование заказчиком" },
              { key: "diff", label: "Сравнение версий" },
              { key: "ai", label: "AI" },
            ]}
          />
          {tab === "content" && <Sections specId={id} ver={ver} onSaved={v.reload} />}
          {tab === "review" && <Reviews specId={id} ver={ver} onDone={reload} />}
          {tab === "clar" && <Clarifications specId={id} ver={ver} projectId={spec.project_id} />}
          {tab === "customer" && <SubmitToCustomer spec={spec} ver={ver} onDone={reload} />}
          {tab === "diff" && <Diff specId={id} versions={versions} />}
          {tab === "ai" && <AIPanel subjectType="SPEC_VERSION" subjectId={ver.id} operations={["SPEC_DRAFT", "SPEC_REVIEW", "CLARIFICATION_GENERATION", "FINAL_COMPLEX_REVIEW"]} />}
        </>
      )}
    </Page>
  );
}

function VersionBar({ spec, ver, hashOK, act, onChange, onNewVersion }: any) {
  const [summary, setSummary] = useState("");
  const [open, setOpen] = useState(false);
  const frozen = !!ver.frozen_at;
  const isCurrent = spec.current_version_id === ver.id;
  return (
    <Card>
      <div className="row">
        <span>
          Версия v{ver.version_number}: <Badge value={ver.status} />
        </span>
        {frozen ? (
          <span className="muted small">
            🔒 зафиксирована {fmtDate(ver.frozen_at)} · SHA-256 <span className="mono">{ver.content_hash?.slice(0, 16)}…</span>{" "}
            {hashOK === true ? "✓ целостность подтверждена" : hashOK === false ? "⚠ ХЭШ НЕ СОВПАДАЕТ" : ""}
          </span>
        ) : (
          <span className="muted small">черновик — разделы можно редактировать</span>
        )}
        <div className="actions">
          {!frozen &&
            (MANUAL[ver.status] ?? []).map((to) => (
              <button
                key={to}
                className="secondary small"
                disabled={act.busy}
                onClick={async () => {
                  await act.run(() => api.post(`/specifications/${spec.id}/versions/${ver.id}/transitions`, { to }), `Статус версии: ${to}`);
                  onChange();
                }}
              >
                → {to}
              </button>
            ))}
          {isCurrent && frozen && (
            <button className="small" onClick={() => setOpen(true)}>
              Новая версия
            </button>
          )}
        </div>
      </div>
      {ver.change_summary && <p className="muted small">Изменения: {ver.change_summary}</p>}
      {open && (
        <Modal title="Новая версия ТЗ" onClose={() => setOpen(false)}>
          <p className="muted small">Будет создана копия текущей версии. Утверждённая версия остаётся неизменной; новую нужно согласовать заново.</p>
          <Field label="Что меняется (обязательно)">
            <textarea value={summary} onChange={(e) => setSummary(e.target.value)} />
          </Field>
          <button
            disabled={!summary.trim() || act.busy}
            onClick={async () => {
              const nv = await act.run(() => api.post(`/specifications/${spec.id}/versions`, { change_summary: summary }));
              if (nv) {
                setOpen(false);
                onNewVersion(nv);
              }
            }}
          >
            Создать
          </button>
        </Modal>
      )}
    </Card>
  );
}

function Sections({ specId, ver, onSaved }: { specId: string; ver: any; onSaved: () => void }) {
  const [editing, setEditing] = useState<string | null>(null);
  const [text, setText] = useState("");
  const act = useAction();
  const frozen = !!ver.frozen_at;
  return (
    <div className="doc">
      <ErrorBox error={act.error} />
      {(ver.sections ?? []).map((s: any) => (
        <Card
          key={s.key}
          title={
            <>
              {s.title} {s.ai_generated && <Badge value="AI" title="Сгенерировано AI, требует проверки" />}
            </>
          }
          actions={
            !frozen &&
            editing !== s.key && (
              <button
                className="ghost small"
                onClick={() => {
                  setEditing(s.key);
                  setText(s.content ?? "");
                }}
              >
                Редактировать
              </button>
            )
          }
        >
          {editing === s.key ? (
            <>
              <textarea className="tall" value={text} onChange={(e) => setText(e.target.value)} />
              <div className="actions">
                <button
                  disabled={act.busy}
                  onClick={async () => {
                    const r = await act.run(() => api.put(`/specifications/${specId}/versions/${ver.id}/sections/${s.key}`, { content: text }));
                    if (r) {
                      setEditing(null);
                      onSaved();
                    }
                  }}
                >
                  Сохранить
                </button>
                <button className="secondary" onClick={() => setEditing(null)}>
                  Отмена
                </button>
              </div>
            </>
          ) : (
            <div className="section-body">{s.content?.trim() ? s.content : <span className="muted">пусто</span>}</div>
          )}
        </Card>
      ))}
    </div>
  );
}

function Reviews({ specId, ver, onDone }: { specId: string; ver: any; onDone: () => void }) {
  const [form, setForm] = useState({ decision: "APPROVED_INTERNALLY", comments: "" });
  const act = useAction();
  const check = useLoad(() => api.get(`/specifications/${specId}/versions/${ver.id}/pre-submit-check`), [ver.id, ver.status]);
  return (
    <Card title="Внутренний review">
      <ErrorBox error={act.error} />
      <Table
        rows={ver.reviews ?? []}
        empty="Отзывов нет"
        columns={[
          { key: "reviewer_name", title: "Ревьюер" },
          { key: "decision", title: "Решение", render: (r: any) => <Badge value={r.decision} /> },
          { key: "comments", title: "Комментарий" },
          { key: "created_at", title: "Когда", render: (r: any) => fmtDate(r.created_at) },
        ]}
      />
      {ver.status === "INTERNAL_REVIEW" && (
        <>
          <div className="row">
            <Select value={form.decision} onChange={(v) => setForm({ ...form, decision: v })} options={["APPROVED_INTERNALLY", "CHANGES_NEEDED"]} />
            <input style={{ flex: 1 }} placeholder="Комментарий" value={form.comments} onChange={(e) => setForm({ ...form, comments: e.target.value })} />
            <button
              disabled={act.busy}
              onClick={async () => {
                const r = await act.run(() => api.post(`/specifications/${specId}/versions/${ver.id}/reviews`, form));
                if (r) onDone();
              }}
            >
              Отправить
            </button>
          </div>
          <p className="muted small">Внутреннее одобрение ≠ утверждение заказчиком. Задачи разблокирует только решение заказчика.</p>
        </>
      )}
      <h3>Проверка перед отправкой заказчику</h3>
      {check.data?.ready ? <div className="alert ok">Версия готова к отправке заказчику.</div> : <ErrorBox error={check.data?.error ? Object.assign(new Error(check.data.error.message), check.data.error) : null} />}
    </Card>
  );
}

function Clarifications({ specId, ver, projectId }: { specId: string; ver: any; projectId: string }) {
  const list = useLoad(() => api.get(`/specifications/${specId}/versions/${ver.id}/clarifications`), [ver.id]);
  const approvers = useLoad(() => api.get(`/projects/${projectId}/approvers`), [projectId]);
  const [q, setQ] = useState({ question: "", contact_id: "" });
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const act = useAction();
  return (
    <Card title="Вопросы заказчику">
      <ErrorBox error={act.error || list.error} />
      <Notice text={act.notice} />
      {(list.data?.items ?? []).map((c: any) => (
        <div key={c.id} className="timeline-item">
          <div>
            <Badge value={c.status} /> {c.question}
          </div>
          {c.answer && (
            <div className="muted small">
              Ответ ({fmtDate(c.answered_at)}): {c.answer}
            </div>
          )}
          {c.status === "OPEN" && (
            <div className="row">
              <input style={{ flex: 1 }} placeholder="Ответ" value={answers[c.id] ?? ""} onChange={(e) => setAnswers({ ...answers, [c.id]: e.target.value })} />
              <button
                className="secondary small"
                disabled={!answers[c.id]?.trim()}
                onClick={async () => {
                  await act.run(() => api.post(`/specifications/clarifications/${c.id}/answer`, { answer: answers[c.id] }), "Ответ записан");
                  list.reload();
                }}
              >
                Записать
              </button>
              <button
                className="ghost small"
                onClick={async () => {
                  await act.run(() => api.post(`/specifications/clarifications/${c.id}/cancel`));
                  list.reload();
                }}
              >
                Отменить
              </button>
            </div>
          )}
        </div>
      ))}
      <div className="row">
        <input style={{ flex: 1 }} placeholder="Новый вопрос" value={q.question} onChange={(e) => setQ({ ...q, question: e.target.value })} />
        <Select value={q.contact_id} onChange={(v) => setQ({ ...q, contact_id: v })} placeholder="Кому (необязательно)" options={(approvers.data?.items ?? []).map((c: any) => ({ value: c.id, label: c.full_name }))} />
        <button
          disabled={!q.question.trim()}
          onClick={async () => {
            const r = await act.run(() => api.post(`/specifications/${specId}/versions/${ver.id}/clarifications`, { question: q.question, contact_id: q.contact_id || null }), "Вопрос создан (отправлен в Telegram, если у контакта есть Telegram)");
            if (r) {
              setQ({ question: "", contact_id: "" });
              list.reload();
            }
          }}
        >
          Спросить
        </button>
      </div>
    </Card>
  );
}

function SubmitToCustomer({ spec, ver, onDone }: { spec: any; ver: any; onDone: () => void }) {
  const approvers = useLoad(() => api.get(`/projects/${spec.project_id}/approvers`), [spec.project_id]);
  const history = useLoad(() => api.get(`/customer-approvals?spec_id=${spec.id}`), [spec.id, ver.status]);
  const [form, setForm] = useState({ contact_ids: [] as string[], channel: "CUSTOMER_LINK", ttl_hours: 168, message: "" });
  const act = useAction();
  const [links, setLinks] = useState<any[]>([]);
  const canSubmit = ver.status === "INTERNAL_REVIEW" || ver.status === "CHANGES_REQUESTED" || ver.ready_to_submit;
  return (
    <Card title="Согласование с заказчиком">
      <ErrorBox error={act.error || approvers.error} />
      <p className="muted small">
        Утвердить ТЗ может только контакт заказчика с правом согласования для этого проекта. Владелец системы не может утвердить ТЗ от имени заказчика. Перед отправкой версия будет зафиксирована (SHA-256).
      </p>
      {canSubmit && (
        <>
          <Field label="Кому отправить">
            <div className="checks">
              {(approvers.data?.items ?? []).length === 0 && <span className="muted">Нет контактов с правом согласования — назначьте их на странице заказчика.</span>}
              {(approvers.data?.items ?? []).map((c: any) => (
                <label key={c.id} className="check">
                  <input
                    type="checkbox"
                    checked={form.contact_ids.includes(c.id)}
                    onChange={(e) => setForm({ ...form, contact_ids: e.target.checked ? [...form.contact_ids, c.id] : form.contact_ids.filter((x) => x !== c.id) })}
                  />
                  {c.full_name} {c.telegram_id ? "· Telegram" : ""}
                </label>
              ))}
            </div>
          </Field>
          <div className="row">
            <Field label="Канал">
              <Select
                value={form.channel}
                onChange={(v) => setForm({ ...form, channel: v })}
                options={[
                  { value: "CUSTOMER_LINK", label: "Ссылка на страницу согласования" },
                  { value: "TELEGRAM", label: "Кнопки в Telegram" },
                  { value: "DASHBOARD_USER", label: "Через Dashboard (контакт — пользователь системы)" },
                ]}
              />
            </Field>
            <Field label="Срок, часов">
              <input type="number" min={1} max={720} value={form.ttl_hours} onChange={(e) => setForm({ ...form, ttl_hours: Number(e.target.value) })} />
            </Field>
          </div>
          <Field label="Сообщение заказчику">
            <textarea value={form.message} onChange={(e) => setForm({ ...form, message: e.target.value })} />
          </Field>
          <button
            disabled={act.busy || form.contact_ids.length === 0}
            onClick={async () => {
              const r = await act.run(() => api.post("/customer-approvals", { version_id: ver.id, ...form }), "Отправлено заказчику");
              if (r) {
                setLinks(r.items ?? []);
                onDone();
              }
            }}
          >
            Отправить на согласование
          </button>
        </>
      )}
      {links.length > 0 && (
        <div className="alert info">
          Ссылки для заказчика (показываются один раз):
          <ul>
            {links.map((l: any) => (
              <li key={l.id}>
                {l.contact_name}: {l.review_url ? <span className="mono">{l.review_url}</span> : "отправлено в Telegram"}
              </li>
            ))}
          </ul>
        </div>
      )}
      <h3>История согласований</h3>
      <Table
        rows={history.data?.items}
        empty="Ещё не отправлялось"
        columns={[
          { key: "version_number", title: "Версия", render: (a: any) => <L to={`/customer-approvals/${a.id}`}>v{a.version_number}</L> },
          { key: "contact_name", title: "Контакт" },
          { key: "channel", title: "Канал" },
          { key: "status", title: "Статус", render: (a: any) => <Badge value={a.status} /> },
          { key: "submitted_at", title: "Отправлено", render: (a: any) => fmtDate(a.submitted_at) },
          { key: "decided_at", title: "Решение", render: (a: any) => fmtDate(a.decided_at) },
        ]}
      />
    </Card>
  );
}

function Diff({ specId, versions }: { specId: string; versions: any[] }) {
  const sorted = [...versions].sort((a, b) => a.version_number - b.version_number);
  const [a, setA] = useState(sorted.length > 1 ? sorted[sorted.length - 2].id : "");
  const [b, setB] = useState(sorted.length > 0 ? sorted[sorted.length - 1].id : "");
  const diff = useLoad(() => (a && b && a !== b ? api.get(`/specifications/${specId}/versions/${a}/diff/${b}`) : Promise.resolve({ items: [] })), [a, b]);
  const opts = sorted.map((x) => ({ value: x.id, label: `v${x.version_number}` }));
  return (
    <Card title="Сравнение версий">
      <div className="row">
        <Select value={a} onChange={setA} options={opts} /> → <Select value={b} onChange={setB} options={opts} />
      </div>
      <ErrorBox error={diff.error} />
      {(diff.data?.items ?? [])
        .filter((s: any) => s.change !== "UNCHANGED")
        .map((s: any) => (
          <div key={s.key}>
            <h3>
              {s.title} <Badge value={s.change} />
            </h3>
            <pre className="diff">
              {(s.lines ?? []).map((l: any, i: number) => (
                <div key={i} className={l.op === "+" ? "add" : l.op === "-" ? "del" : ""}>
                  {(l.op === "=" ? " " : l.op) + " " + l.text}
                </div>
              ))}
            </pre>
          </div>
        ))}
      {a === b && <p className="muted">Выберите две разные версии.</p>}
    </Card>
  );
}
