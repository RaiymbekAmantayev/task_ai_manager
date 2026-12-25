import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, fmtDate, newIdempotencyKey, qs } from "../api";
import { Badge, Card, ErrorBox, Field, KV, L, Modal, Notice, Page, Select, Table, useAction, useLoad } from "../ui";
import { BUSINESS_PRIORITIES, PRIORITIES, ProjectPicker, REQUEST_STATUSES, REQUEST_TYPES, REQUIREMENT_KINDS, REQUIREMENT_STATUSES, TASK_TYPES, lines } from "./common";
import { AIPanel } from "./AI";

export function RequestsPage() {
  const [f, setF] = useState({ project_id: "", status: "", type: "", q: "" });
  const list = useLoad(() => api.get("/requirements/requests" + qs({ ...f, limit: 200 })), [JSON.stringify(f)]);
  const [open, setOpen] = useState(false);
  return (
    <Page title="Обращения заказчиков" actions={<button onClick={() => setOpen(true)}>Новое обращение</button>}>
      <div className="filters">
        <ProjectPicker value={f.project_id} onChange={(v) => setF({ ...f, project_id: v })} />
        <Select value={f.status} onChange={(v) => setF({ ...f, status: v })} options={REQUEST_STATUSES} placeholder="Любой статус" />
        <Select value={f.type} onChange={(v) => setF({ ...f, type: v })} options={REQUEST_TYPES} placeholder="Любой тип" />
        <input placeholder="Поиск" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Обращений нет"
          columns={[
            { key: "key", title: "Ключ", render: (r: any) => <L to={`/requests/${r.id}`}>{r.key}</L> },
            { key: "title", title: "Название" },
            { key: "request_type", title: "Тип" },
            { key: "customer_name", title: "Заказчик", render: (r: any) => r.customer_name ?? "—" },
            { key: "business_priority", title: "Важность", render: (r: any) => <Badge value={r.business_priority} /> },
            { key: "status", title: "Статус", render: (r: any) => <Badge value={r.status} /> },
            { key: "created_at", title: "Создано", render: (r: any) => fmtDate(r.created_at) },
          ]}
        />
      </Card>
      {open && <NewRequest onClose={() => setOpen(false)} defaultProject={f.project_id} />}
    </Page>
  );
}

function NewRequest({ onClose, defaultProject }: { onClose: () => void; defaultProject: string }) {
  const [form, setForm] = useState({ project_id: defaultProject, customer_id: "", request_type: "BUG", title: "", description: "", expected_result: "", actual_result: "", business_priority: "MEDIUM" });
  const customers = useLoad(() => (form.project_id ? api.get(`/customers?project_id=${form.project_id}`) : Promise.resolve({ items: [] })), [form.project_id]);
  const [key] = useState(newIdempotencyKey());
  const act = useAction();
  const nav = useNavigate();
  return (
    <Modal title="Новое обращение" onClose={onClose}>
      <ErrorBox error={act.error} />
      <Field label="Проект">
        <ProjectPicker value={form.project_id} onChange={(v) => setForm({ ...form, project_id: v })} allowAll={false} />
      </Field>
      <Field label="Заказчик">
        <Select value={form.customer_id} onChange={(v) => setForm({ ...form, customer_id: v })} placeholder="— не указан —" options={(customers.data?.items ?? []).map((c: any) => ({ value: c.id, label: c.name }))} />
      </Field>
      <div className="row">
        <Field label="Тип">
          <Select value={form.request_type} onChange={(v) => setForm({ ...form, request_type: v })} options={REQUEST_TYPES} />
        </Field>
        <Field label="Важность для бизнеса">
          <Select value={form.business_priority} onChange={(v) => setForm({ ...form, business_priority: v })} options={BUSINESS_PRIORITIES} />
        </Field>
      </div>
      <Field label="Заголовок">
        <input value={form.title} onChange={(e) => setForm({ ...form, title: e.target.value })} />
      </Field>
      <Field label="Описание (как сформулировал заказчик)">
        <textarea value={form.description} onChange={(e) => setForm({ ...form, description: e.target.value })} />
      </Field>
      <Field label="Ожидаемый результат">
        <textarea value={form.expected_result} onChange={(e) => setForm({ ...form, expected_result: e.target.value })} />
      </Field>
      {form.request_type === "BUG" && (
        <Field label="Фактический результат">
          <textarea value={form.actual_result} onChange={(e) => setForm({ ...form, actual_result: e.target.value })} />
        </Field>
      )}
      <button
        disabled={act.busy || !form.project_id || !form.title.trim()}
        onClick={async () => {
          const r = await act.run(() =>
            api.post(
              "/requirements/requests",
              {
                ...form,
                customer_id: form.customer_id || null,
                expected_result: form.expected_result || null,
                actual_result: form.actual_result || null,
              },
              { "Idempotency-Key": key },
            ),
          );
          if (r) nav(`/requests/${r.id}`);
        }}
      >
        Создать
      </button>
    </Modal>
  );
}

export function RequestPage() {
  const { id = "" } = useParams();
  const d = useLoad(() => api.get(`/requirements/requests/${id}`), [id]);
  const act = useAction();
  const nav = useNavigate();
  const [newReq, setNewReq] = useState({ statement: "", kind: "FUNCTIONAL" });
  const [questions, setQuestions] = useState("");
  const [convert, setConvert] = useState<any>(null);
  const [editReq, setEditReq] = useState<any>(null);
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [statusForm, setStatusForm] = useState<{ status: string; reason: string } | null>(null);

  if (d.error) return <ErrorBox error={d.error} />;
  if (!d.data) return null;
  const r = d.data.request;
  const an = r.analysis;

  return (
    <Page
      title={
        <>
          {r.key} <span className="muted">{r.title}</span>
        </>
      }
      actions={
        <>
          <button className="secondary" disabled={act.busy} onClick={async () => { await act.run(() => api.post(`/requirements/requests/${id}/analyze`), "Анализ выполнен"); d.reload(); }}>
            Анализ (без AI)
          </button>
          <button disabled={r.status === "CONVERTED"} onClick={() => setConvert({ spec_title: r.title, create_task: true, task_type: r.request_type === "GENERAL" ? "MAINTENANCE" : r.request_type, priority: "P3" })}>
            Создать ТЗ
          </button>
          <button className="ghost" onClick={() => setStatusForm({ status: "REJECTED", reason: "" })}>
            Статус…
          </button>
        </>
      }
    >
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <div className="grid two">
        <Card title="Обращение">
          <KV
            items={[
              ["Статус", <Badge value={r.status} />],
              ["Тип", r.request_type],
              ["Заказчик", r.customer_name ?? "—"],
              ["Важность", r.business_priority ?? "—"],
              ["Канал", r.source_channel],
              ["Автор", r.created_by_name],
              ["Создано", fmtDate(r.created_at)],
            ]}
          />
          <h3>Описание</h3>
          <div className="section-body">{r.description}</div>
          {r.expected_result && (
            <>
              <h3>Ожидаемый результат</h3>
              <div className="section-body">{r.expected_result}</div>
            </>
          )}
          {r.actual_result && (
            <>
              <h3>Фактический результат</h3>
              <div className="section-body">{r.actual_result}</div>
            </>
          )}
        </Card>
        <Card title="Анализ">
          {!an ? (
            <p className="muted">Анализ ещё не выполнялся.</p>
          ) : (
            <>
              <p className="muted small">
                Метод: {an.method} · {fmtDate(an.analyzed_at)}
              </p>
              {an.missing_information?.length > 0 && (
                <>
                  <h3>Не хватает информации</h3>
                  <ul>{an.missing_information.map((x: string) => <li key={x}>{x}</li>)}</ul>
                </>
              )}
              {an.suggested_questions?.length > 0 && (
                <>
                  <h3>Предлагаемые вопросы</h3>
                  <ul>{an.suggested_questions.map((x: string) => <li key={x}>{x}</li>)}</ul>
                  <button className="ghost small" onClick={() => setQuestions(an.suggested_questions.join("\n"))}>
                    Использовать как уточнения
                  </button>
                </>
              )}
              {an.possible_duplicates?.length > 0 && (
                <>
                  <h3>Возможные дубликаты</h3>
                  <ul>
                    {an.possible_duplicates.map((x: any) => (
                      <li key={x.id}>
                        {x.ref} {x.title} <span className="muted">({Math.round(x.score * 100)}%)</span>
                      </li>
                    ))}
                  </ul>
                </>
              )}
              {an.potential_conflicts?.length > 0 && (
                <>
                  <h3>Возможные противоречия</h3>
                  <ul>{an.potential_conflicts.map((x: any, i: number) => <li key={i}>{typeof x === "string" ? x : JSON.stringify(x)}</li>)}</ul>
                </>
              )}
            </>
          )}
        </Card>
      </div>

      <Card title="Требования">
        <Table
          rows={d.data.requirements}
          empty="Требования ещё не выделены"
          columns={[
            { key: "code", title: "Код" },
            { key: "statement", title: "Формулировка" },
            { key: "kind", title: "Вид" },
            { key: "status", title: "Статус", render: (q: any) => <Badge value={q.status} /> },
            { key: "flags", title: "", render: (q: any) => [q.is_assumption && "допущение", q.confirmed_by_customer && "подтверждено заказчиком"].filter(Boolean).join(", ") },
            { key: "edit", title: "", render: (q: any) => <button className="ghost small" onClick={() => setEditReq({ ...q, reason: "" })}>Изменить</button> },
          ]}
        />
        <div className="row" style={{ marginTop: 12 }}>
          <input style={{ flex: 1 }} placeholder="Новое требование" value={newReq.statement} onChange={(e) => setNewReq({ ...newReq, statement: e.target.value })} />
          <Select value={newReq.kind} onChange={(v) => setNewReq({ ...newReq, kind: v })} options={REQUIREMENT_KINDS} />
          <button
            disabled={!newReq.statement.trim()}
            onClick={async () => {
              const x = await act.run(() => api.post(`/requirements/requests/${id}/requirements`, { ...newReq, status: "DRAFT" }));
              if (x) {
                setNewReq({ statement: "", kind: "FUNCTIONAL" });
                d.reload();
              }
            }}
          >
            Добавить
          </button>
        </div>
      </Card>

      <Card title="Уточнения у заказчика">
        {(d.data.clarifications ?? []).map((c: any) => (
          <div key={c.id} className="timeline-item">
            <div>
              <Badge value={c.status} /> {c.question}
            </div>
            {(c.answers ?? []).map((a: any, i: number) => (
              <div key={i} className="muted small">
                Ответ ({a.channel}, {fmtDate(a.answered_at)}): {a.answer}
              </div>
            ))}
            {c.status === "OPEN" && (
              <div className="row">
                <input style={{ flex: 1 }} placeholder="Записать ответ заказчика" value={answers[c.id] ?? ""} onChange={(e) => setAnswers({ ...answers, [c.id]: e.target.value })} />
                <button
                  className="secondary"
                  disabled={!answers[c.id]?.trim()}
                  onClick={async () => {
                    await act.run(() => api.post(`/requirements/clarifications/${c.id}/answers`, { answer: answers[c.id], channel: "DASHBOARD" }), "Ответ сохранён");
                    d.reload();
                  }}
                >
                  Сохранить
                </button>
              </div>
            )}
          </div>
        ))}
        <Field label="Новые вопросы (по одному на строку)">
          <textarea value={questions} onChange={(e) => setQuestions(e.target.value)} />
        </Field>
        <button
          className="secondary"
          disabled={lines(questions).length === 0}
          onClick={async () => {
            const x = await act.run(() => api.post(`/requirements/requests/${id}/clarifications`, { questions: lines(questions) }), "Вопросы созданы");
            if (x) {
              setQuestions("");
              d.reload();
            }
          }}
        >
          Задать вопросы
        </button>
      </Card>

      <AIPanel subjectType="REQUIREMENT" subjectId={id} operations={["REQUIREMENT_EXTRACTION", "CLARIFICATION_GENERATION"]} />

      {convert && (
        <Modal title="Создать ТЗ из обращения" onClose={() => setConvert(null)}>
          <Field label="Название ТЗ">
            <input value={convert.spec_title} onChange={(e) => setConvert({ ...convert, spec_title: e.target.value })} />
          </Field>
          <label className="check">
            <input type="checkbox" checked={convert.create_task} onChange={(e) => setConvert({ ...convert, create_task: e.target.checked })} />
            Сразу создать задачу (будет в BACKLOG до утверждения ТЗ заказчиком)
          </label>
          {convert.create_task && (
            <div className="row">
              <Field label="Тип задачи">
                <Select value={convert.task_type} onChange={(v) => setConvert({ ...convert, task_type: v })} options={TASK_TYPES} />
              </Field>
              <Field label="Приоритет">
                <Select value={convert.priority} onChange={(v) => setConvert({ ...convert, priority: v })} options={PRIORITIES} />
              </Field>
            </div>
          )}
          <button
            disabled={act.busy || !convert.spec_title.trim()}
            onClick={async () => {
              const x = await act.run(() => api.post(`/requirements/requests/${id}/convert`, convert));
              if (x) nav(`/specifications/${x.spec_id}`);
            }}
          >
            Создать
          </button>
        </Modal>
      )}
      {editReq && (
        <Modal title={`Требование ${editReq.code}`} onClose={() => setEditReq(null)}>
          <Field label="Формулировка">
            <textarea value={editReq.statement} onChange={(e) => setEditReq({ ...editReq, statement: e.target.value })} />
          </Field>
          <div className="row">
            <Field label="Вид">
              <Select value={editReq.kind} onChange={(v) => setEditReq({ ...editReq, kind: v })} options={REQUIREMENT_KINDS} />
            </Field>
            <Field label="Статус">
              <Select value={editReq.status} onChange={(v) => setEditReq({ ...editReq, status: v })} options={REQUIREMENT_STATUSES} />
            </Field>
          </div>
          <label className="check">
            <input type="checkbox" checked={!!editReq.is_assumption} onChange={(e) => setEditReq({ ...editReq, is_assumption: e.target.checked })} /> Допущение
          </label>
          <label className="check">
            <input type="checkbox" checked={!!editReq.confirmed_by_customer} onChange={(e) => setEditReq({ ...editReq, confirmed_by_customer: e.target.checked })} /> Подтверждено заказчиком
          </label>
          <Field label="Причина изменения">
            <input value={editReq.reason} onChange={(e) => setEditReq({ ...editReq, reason: e.target.value })} />
          </Field>
          <button
            disabled={act.busy}
            onClick={async () => {
              const x = await act.run(() =>
                api.patch(`/requirements/${editReq.id}`, {
                  statement: editReq.statement,
                  kind: editReq.kind,
                  status: editReq.status,
                  is_assumption: editReq.is_assumption,
                  confirmed_by_customer: editReq.confirmed_by_customer,
                  reason: editReq.reason,
                }),
              );
              if (x) {
                setEditReq(null);
                d.reload();
              }
            }}
          >
            Сохранить (история версий сохраняется)
          </button>
        </Modal>
      )}
      {statusForm && (
        <Modal title="Сменить статус обращения" onClose={() => setStatusForm(null)}>
          <Field label="Статус">
            <Select value={statusForm.status} onChange={(v) => setStatusForm({ ...statusForm, status: v })} options={["NEW", "ANALYZING", "CLARIFICATION", "REJECTED"]} />
          </Field>
          <Field label="Причина">
            <textarea value={statusForm.reason} onChange={(e) => setStatusForm({ ...statusForm, reason: e.target.value })} />
          </Field>
          <button
            onClick={async () => {
              const x = await act.run(() => api.post(`/requirements/requests/${id}/status`, statusForm));
              if (x) {
                setStatusForm(null);
                d.reload();
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
    </Page>
  );
}
