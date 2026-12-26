import { useState } from "react";
import { useNavigate, useParams } from "react-router-dom";
import { api, fmtDate, newIdempotencyKey, qs } from "../api";
import { Badge, Card, ErrorBox, Field, JsonView, KV, L, Modal, Notice, Page, Select, Table, Tabs, useAction, useLoad } from "../ui";
import { INVESTIGATION_STATUSES, INVESTIGATION_TYPES, PRIORITIES, ProjectPicker, download } from "./common";
import { AIPanel } from "./AI";

export function InvestigationsPage() {
  const [f, setF] = useState({ project_id: "", status: "", type: "", q: "" });
  const list = useLoad(() => api.get("/investigations" + qs({ ...f, limit: 200 })), [JSON.stringify(f)]);
  const [open, setOpen] = useState(false);
  return (
    <Page title="Расследования" actions={<button onClick={() => setOpen(true)}>Новое расследование</button>}>
      <div className="filters">
        <ProjectPicker value={f.project_id} onChange={(v) => setF({ ...f, project_id: v })} />
        <Select value={f.status} onChange={(v) => setF({ ...f, status: v })} options={INVESTIGATION_STATUSES} placeholder="Любой статус" />
        <Select value={f.type} onChange={(v) => setF({ ...f, type: v })} options={INVESTIGATION_TYPES} placeholder="Любой тип" />
        <input placeholder="Поиск" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
      </div>
      <ErrorBox error={list.error} />
      <Card>
        <Table
          rows={list.data?.items}
          empty="Расследований нет"
          columns={[
            { key: "key", title: "Ключ", render: (i: any) => <L to={`/investigations/${i.id}`}>{i.key}</L> },
            { key: "title", title: "Название" },
            { key: "type", title: "Тип" },
            { key: "external_system", title: "Система", render: (i: any) => i.external_system ?? "—" },
            { key: "status", title: "Статус", render: (i: any) => <Badge value={i.status} /> },
            { key: "created_at", title: "Создано", render: (i: any) => fmtDate(i.created_at) },
          ]}
        />
      </Card>
      {open && <NewInvestigation onClose={() => setOpen(false)} defaultProject={f.project_id} />}
    </Page>
  );
}

function NewInvestigation({ onClose, defaultProject }: { onClose: () => void; defaultProject: string }) {
  const [form, setForm] = useState({
    project_id: defaultProject, type: "INTEGRATION_FAILURE", title: "", problem_description: "", external_system: "", object_type: "", object_id: "",
    time_from: "", time_to: "", timezone: "Asia/Almaty", request_id: "", correlation_id: "", expected_behavior: "", actual_behavior: "",
  });
  const [key] = useState(newIdempotencyKey());
  const act = useAction();
  const nav = useNavigate();
  const set = (k: string) => (e: any) => setForm({ ...form, [k]: e.target.value });
  return (
    <Modal title="Новое расследование" onClose={onClose}>
      <ErrorBox error={act.error} />
      <Field label="Проект">
        <ProjectPicker value={form.project_id} onChange={(v) => setForm({ ...form, project_id: v })} allowAll={false} />
      </Field>
      <div className="row">
        <Field label="Тип">
          <Select value={form.type} onChange={(v) => setForm({ ...form, type: v })} options={INVESTIGATION_TYPES} />
        </Field>
        <Field label="Внешняя система">
          <Select value={form.external_system} onChange={(v) => setForm({ ...form, external_system: v })} placeholder="—" options={["AMOCRM", "HOLLIHOP", "HH", "MOCK", "INTERNAL"]} />
        </Field>
      </div>
      <Field label="Название">
        <input value={form.title} onChange={set("title")} />
      </Field>
      <Field label="Описание проблемы">
        <textarea value={form.problem_description} onChange={set("problem_description")} />
      </Field>
      <div className="row">
        <Field label="Тип объекта">
          <input value={form.object_type} onChange={set("object_type")} placeholder="lead / vacancy / deal" />
        </Field>
        <Field label="ID объекта">
          <input value={form.object_id} onChange={set("object_id")} />
        </Field>
      </div>
      <div className="row">
        <Field label="Период с">
          <input type="datetime-local" value={form.time_from} onChange={set("time_from")} />
        </Field>
        <Field label="по">
          <input type="datetime-local" value={form.time_to} onChange={set("time_to")} />
        </Field>
        <Field label="Часовой пояс">
          <input value={form.timezone} onChange={set("timezone")} />
        </Field>
      </div>
      <div className="row">
        <Field label="request_id">
          <input value={form.request_id} onChange={set("request_id")} />
        </Field>
        <Field label="correlation_id">
          <input value={form.correlation_id} onChange={set("correlation_id")} />
        </Field>
      </div>
      <Field label="Ожидаемое поведение">
        <textarea value={form.expected_behavior} onChange={set("expected_behavior")} />
      </Field>
      <Field label="Фактическое поведение">
        <textarea value={form.actual_behavior} onChange={set("actual_behavior")} />
      </Field>
      <button
        disabled={act.busy || !form.project_id || !form.title.trim()}
        onClick={async () => {
          const body: any = { ...form, time_from: form.time_from ? new Date(form.time_from).toISOString() : null, time_to: form.time_to ? new Date(form.time_to).toISOString() : null };
          const r = await act.run(() => api.post("/investigations", body, { "Idempotency-Key": key }));
          if (r) nav(`/investigations/${r.id}`);
        }}
      >
        Создать
      </button>
    </Modal>
  );
}

export function InvestigationPage() {
  const { id = "" } = useParams();
  const d = useLoad(() => api.get(`/investigations/${id}`), [id]);
  const [tab, setTab] = useState("overview");
  const act = useAction();
  const [trans, setTrans] = useState({ to: "", reason: "" });
  if (d.error) return <ErrorBox error={d.error} />;
  if (!d.data) return null;
  const inv = d.data.investigation;
  return (
    <Page
      title={
        <>
          {inv.key} <span className="muted">{inv.title}</span>
        </>
      }
      actions={
        <>
          <button className="ghost" onClick={() => download(`/investigations/${id}/export?format=md`)}>
            Экспорт .md
          </button>
          <button className="ghost" onClick={() => download(`/investigations/${id}/export?format=json`)}>
            Экспорт .json
          </button>
        </>
      }
    >
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <Tabs
        active={tab}
        onChange={setTab}
        tabs={[
          { key: "overview", label: "Обзор" },
          { key: "data", label: "Сбор данных" },
          { key: "timeline", label: "Timeline" },
          { key: "findings", label: "Факты и гипотезы" },
          { key: "report", label: "Отчёт" },
          { key: "ai", label: "AI" },
        ]}
      />
      {tab === "overview" && (
        <div className="grid two">
          <Card title="Расследование">
            <KV
              items={[
                ["Статус", <Badge value={inv.status} />],
                ["Тип", inv.type],
                ["Система", inv.external_system ?? "—"],
                ["Объект", [inv.primary_object_type, inv.primary_object_id].filter(Boolean).join(" #") || "—"],
                ["Период", `${fmtDate(inv.time_from, inv.timezone)} — ${fmtDate(inv.time_to, inv.timezone)} (${inv.timezone})`],
                ["request_id / correlation_id", [inv.request_id, inv.correlation_id].filter(Boolean).join(" / ") || "—"],
                ["Автор", inv.created_by_name],
              ]}
            />
            <h3>Проблема</h3>
            <div className="section-body">{inv.problem_description || "—"}</div>
            {inv.expected_behavior && (
              <>
                <h3>Ожидалось</h3>
                <div className="section-body">{inv.expected_behavior}</div>
              </>
            )}
            {inv.actual_behavior && (
              <>
                <h3>Фактически</h3>
                <div className="section-body">{inv.actual_behavior}</div>
              </>
            )}
            <div className="row" style={{ marginTop: 12 }}>
              <Select value={trans.to} onChange={(v) => setTrans({ ...trans, to: v })} options={INVESTIGATION_STATUSES.filter((s) => s !== inv.status)} placeholder="Сменить статус…" />
              <input placeholder="Причина" value={trans.reason} onChange={(e) => setTrans({ ...trans, reason: e.target.value })} />
              <button
                className="secondary"
                disabled={!trans.to}
                onClick={async () => {
                  const r = await act.run(() => api.post(`/investigations/${id}/transitions`, trans));
                  if (r) {
                    setTrans({ to: "", reason: "" });
                    d.reload();
                  }
                }}
              >
                Применить
              </button>
            </div>
          </Card>
          <Objects invId={id} objects={d.data.objects ?? []} onDone={d.reload} />
        </div>
      )}
      {tab === "data" && <DataCollection invId={id} inv={inv} onDone={d.reload} />}
      {tab === "timeline" && <Timeline invId={id} tz={inv.timezone} />}
      {tab === "findings" && <Findings invId={id} />}
      {tab === "report" && <Reports invId={id} />}
      {tab === "ai" && <AIPanel subjectType="INVESTIGATION" subjectId={id} operations={["INCIDENT_TIMELINE_EXPLANATION", "ROOT_CAUSE_INVESTIGATION", "LARGE_INTEGRATION_INVESTIGATION"]} />}
    </Page>
  );
}

function Objects({ invId, objects, onDone }: { invId: string; objects: any[]; onDone: () => void }) {
  const [o, setO] = useState({ system: "AMOCRM", object_type: "", object_id: "" });
  const act = useAction();
  return (
    <Card title="Объекты расследования">
      <ErrorBox error={act.error} />
      <Table
        rows={objects}
        empty="Нет объектов"
        columns={[
          { key: "system", title: "Система" },
          { key: "object_type", title: "Тип" },
          { key: "object_id", title: "ID" },
          { key: "role", title: "Роль" },
          { key: "discovered_via", title: "Источник" },
        ]}
      />
      <div className="row">
        <Select value={o.system} onChange={(v) => setO({ ...o, system: v })} options={["AMOCRM", "HOLLIHOP", "HH", "MOCK", "INTERNAL"]} />
        <input placeholder="тип" value={o.object_type} onChange={(e) => setO({ ...o, object_type: e.target.value })} />
        <input placeholder="id" value={o.object_id} onChange={(e) => setO({ ...o, object_id: e.target.value })} />
        <button
          className="secondary"
          disabled={!o.object_type || !o.object_id}
          onClick={async () => {
            await act.run(() => api.post(`/investigations/${invId}/objects`, o));
            setO({ ...o, object_id: "" });
            onDone();
          }}
        >
          Добавить
        </button>
      </div>
    </Card>
  );
}

function DataCollection({ invId, inv, onDone }: { invId: string; inv: any; onDone: () => void }) {
  const sources = useLoad(() => api.get(`/investigations/${invId}/data-sources`), [invId]);
  const evidence = useLoad(() => api.get(`/investigations/${invId}/evidence`), [invId]);
  const act = useAction();
  const [file, setFile] = useState<File | null>(null);
  const [sys, setSys] = useState("BACKEND");
  const [tz, setTz] = useState(inv.timezone || "UTC");
  const [uploadMsg, setUploadMsg] = useState("");
  const reload = () => {
    sources.reload();
    evidence.reload();
    onDone();
  };
  return (
    <>
      <ErrorBox error={act.error} />
      <Notice text={act.notice || uploadMsg} />
      <Card
        title="Источники данных"
        actions={
          <button
            disabled={act.busy}
            onClick={async () => {
              await act.run(() => api.post(`/investigations/${invId}/collect`), "Сбор данных запущен (выполняется в фоне, read-only)");
              setTimeout(reload, 3000);
            }}
          >
            Собрать данные из подключений
          </button>
        }
      >
        <Table
          rows={sources.data?.items}
          empty="Сбор ещё не запускался"
          columns={[
            { key: "source_kind", title: "Источник" },
            { key: "object", title: "Объект", render: (s: any) => [s.object_type, s.object_id].filter(Boolean).join(" #") || "—" },
            { key: "status", title: "Статус", render: (s: any) => <Badge value={s.status} /> },
            { key: "requests_made", title: "Запросов" },
            { key: "items_collected", title: "Записей" },
            { key: "error", title: "Ошибка / чего не хватает", render: (s: any) => s.error ?? s.missing_info ?? "—" },
          ]}
        />
      </Card>
      <Card title="Загрузить логи">
        <p className="muted small">Поддерживаются JSON-lines и текстовые логи. Секреты и персональные данные маскируются до сохранения. До 20 МБ.</p>
        <div className="row">
          <input type="file" onChange={(e) => setFile(e.target.files?.[0] ?? null)} />
          <input value={sys} onChange={(e) => setSys(e.target.value)} placeholder="система" />
          <input value={tz} onChange={(e) => setTz(e.target.value)} placeholder="часовой пояс логов" />
          <button
            disabled={!file || act.busy}
            onClick={async () => {
              const fd = new FormData();
              fd.append("file", file!);
              fd.append("system", sys);
              fd.append("timezone", tz);
              const r = await act.run(() => api.upload(`/investigations/${invId}/evidence`, fd));
              if (r) {
                setUploadMsg(`Загружено: строк ${r.lines}, событий ${r.events}, пропущено ${r.skipped_lines}, замаскировано ${r.redactions}`);
                reload();
              }
            }}
          >
            Загрузить
          </button>
        </div>
      </Card>
      <Card title="Доказательства (evidence)">
        <Table
          rows={evidence.data?.items}
          empty="Нет доказательств"
          columns={[
            { key: "kind", title: "Вид" },
            { key: "src", title: "Источник", render: (e: any) => e.file_name ?? (e.request_method ? `${e.request_method} ${e.request_url}` : "—") },
            { key: "response_status", title: "HTTP", render: (e: any) => e.response_status ?? "—" },
            { key: "size", title: "Размер" },
            { key: "sha256", title: "SHA-256", render: (e: any) => <span className="mono small">{e.sha256?.slice(0, 12)}…</span> },
            { key: "redactions", title: "Маскировано" },
            { key: "collected_at", title: "Когда", render: (e: any) => fmtDate(e.collected_at) },
            { key: "dl", title: "", render: (e: any) => <button className="ghost small" onClick={() => download(`/investigations/${invId}/evidence/${e.id}`)}>Открыть</button> },
          ]}
        />
      </Card>
    </>
  );
}

function Timeline({ invId, tz }: { invId: string; tz: string }) {
  const [f, setF] = useState({ system: "", event_type: "", q: "", tz });
  const ev = useLoad(() => api.get(`/investigations/${invId}/events` + qs(f)), [invId, JSON.stringify(f)]);
  const act = useAction();
  const linksByEvent: Record<string, any[]> = {};
  for (const l of ev.data?.links ?? []) {
    (linksByEvent[l.event_a_id] ??= []).push(l);
    (linksByEvent[l.event_b_id] ??= []).push(l);
  }
  return (
    <Card
      title="Хронология событий"
      actions={
        <button
          className="secondary"
          disabled={act.busy}
          onClick={async () => {
            await act.run(() => api.post(`/investigations/${invId}/correlate`), "Корреляция выполнена");
            ev.reload();
          }}
        >
          Связать события (корреляция)
        </button>
      }
    >
      <Notice text={act.notice} />
      <ErrorBox error={act.error || ev.error} />
      <div className="filters">
        <input placeholder="система" value={f.system} onChange={(e) => setF({ ...f, system: e.target.value })} />
        <input placeholder="тип события" value={f.event_type} onChange={(e) => setF({ ...f, event_type: e.target.value })} />
        <input placeholder="поиск" value={f.q} onChange={(e) => setF({ ...f, q: e.target.value })} />
        <input placeholder="часовой пояс" value={f.tz} onChange={(e) => setF({ ...f, tz: e.target.value })} />
      </div>
      <p className="muted small">
        Сортировка по времени события (occurred_at), при его отсутствии — по sent/received/processed. Связи EXACT — по общим идентификаторам; HYPOTHESIS — только по близости во времени.
      </p>
      <Table
        rows={ev.data?.items}
        empty="Событий нет — соберите данные или загрузите логи"
        columns={[
          { key: "local_time", title: "Время", render: (e: any) => <span title={`${e.sort_basis}: ${e.sort_at}`}>{e.local_time ?? fmtDate(e.sort_at)}</span> },
          { key: "system", title: "Система" },
          { key: "event_type", title: "Событие" },
          { key: "object", title: "Объект", render: (e: any) => [e.object_type, e.object_id].filter(Boolean).join(" #") || "—" },
          { key: "actor", title: "Кто", render: (e: any) => e.actor ?? "—" },
          { key: "ids", title: "Идентификаторы", render: (e: any) => <span className="small mono">{[e.request_id, e.correlation_id, e.webhook_id].filter(Boolean).join(" ")}</span> },
          {
            key: "links",
            title: "Связи",
            render: (e: any) =>
              (linksByEvent[e.id] ?? []).map((l: any) => (
                <span key={l.id}>
                  <Badge value={l.certainty} title={`${l.match_type}: ${l.match_value ?? ""}`} />{" "}
                </span>
              )),
          },
          { key: "evidence_id", title: "Evidence", render: (e: any) => (e.evidence_id ? <button className="ghost small" onClick={() => download(`/investigations/${invId}/evidence/${e.evidence_id}`)}>↗</button> : "—") },
        ]}
      />
    </Card>
  );
}

function Findings({ invId }: { invId: string }) {
  const findings = useLoad(() => api.get(`/investigations/${invId}/findings`), [invId]);
  const hyps = useLoad(() => api.get(`/investigations/${invId}/hypotheses`), [invId]);
  const act = useAction();
  const [fnd, setFnd] = useState({ classification: "FACT", category: "WHAT", statement: "", evidence: "" });
  const [hyp, setHyp] = useState({ statement: "", is_root_cause_candidate: true });
  const [task, setTask] = useState<any>(null);
  const nav = useNavigate();
  return (
    <>
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <Card title="Факты, ошибки, неизвестное">
        <Table
          rows={findings.data?.items}
          empty="Нет записей"
          columns={[
            { key: "classification", title: "Класс", render: (x: any) => <Badge value={x.classification} /> },
            { key: "category", title: "Категория" },
            { key: "statement", title: "Утверждение" },
            { key: "evidence_ids", title: "Evidence", render: (x: any) => (x.evidence_ids ?? []).length },
            { key: "ai_generated", title: "", render: (x: any) => (x.ai_generated ? <Badge value="AI" /> : "") },
            { key: "t", title: "", render: (x: any) => <button className="ghost small" onClick={() => setTask({ finding_id: x.id, type: "BUG", title: x.statement.slice(0, 120), description: x.statement, priority: "P2" })}>Создать задачу</button> },
          ]}
        />
        <div className="row">
          <Select value={fnd.classification} onChange={(v) => setFnd({ ...fnd, classification: v })} options={["FACT", "HYPOTHESIS", "UNKNOWN"]} />
          <Select
            value={fnd.category}
            onChange={(v) => setFnd({ ...fnd, category: v })}
            options={["WHAT", "WHEN", "TRIGGER", "SOURCE_SYSTEM", "PROPAGATION", "FAILURE_STAGE", "EXECUTED_OPS", "NOT_EXECUTED_OPS", "DATA_CHANGED", "DATA_UNCHANGED", "ROOT_CAUSE", "CONSEQUENCES", "ERROR", "MISSING_EVIDENCE", "RECOMMENDATION"]}
          />
          <input style={{ flex: 1 }} placeholder="Утверждение" value={fnd.statement} onChange={(e) => setFnd({ ...fnd, statement: e.target.value })} />
          <input placeholder="evidence id через запятую" value={fnd.evidence} onChange={(e) => setFnd({ ...fnd, evidence: e.target.value })} />
          <button
            disabled={!fnd.statement.trim()}
            onClick={async () => {
              const r = await act.run(() =>
                api.post(`/investigations/${invId}/findings`, {
                  classification: fnd.classification,
                  category: fnd.category,
                  statement: fnd.statement,
                  evidence_ids: fnd.evidence.split(",").map((s) => s.trim()).filter(Boolean),
                }),
              );
              if (r) {
                setFnd({ ...fnd, statement: "", evidence: "" });
                findings.reload();
              }
            }}
          >
            Добавить
          </button>
        </div>
        <p className="muted small">FACT требует ссылки на evidence. Без доказательств запись остаётся гипотезой.</p>
      </Card>
      <Card title="Гипотезы о первопричине">
        <Table
          rows={hyps.data?.items}
          empty="Нет гипотез"
          columns={[
            { key: "statement", title: "Гипотеза" },
            { key: "status", title: "Статус", render: (h: any) => <Badge value={h.status} /> },
            { key: "ai_generated", title: "", render: (h: any) => (h.ai_generated ? <Badge value="AI" /> : "") },
            {
              key: "a",
              title: "",
              render: (h: any) =>
                h.status === "OPEN" && (
                  <div className="actions">
                    <button
                      className="small"
                      onClick={async () => {
                        const ids = prompt("ID evidence, подтверждающих первопричину (через запятую):") ?? "";
                        const list = ids.split(",").map((s) => s.trim()).filter(Boolean);
                        if (list.length === 0) return;
                        await act.run(() => api.post(`/investigations/${invId}/hypotheses/${h.id}/decision`, { confirm: true, evidence_ids: list }), "Первопричина подтверждена");
                        hyps.reload();
                      }}
                    >
                      Подтвердить
                    </button>
                    <button
                      className="ghost small"
                      onClick={async () => {
                        await act.run(() => api.post(`/investigations/${invId}/hypotheses/${h.id}/decision`, { confirm: false }));
                        hyps.reload();
                      }}
                    >
                      Отклонить
                    </button>
                  </div>
                ),
            },
          ]}
        />
        <div className="row">
          <input style={{ flex: 1 }} placeholder="Новая гипотеза" value={hyp.statement} onChange={(e) => setHyp({ ...hyp, statement: e.target.value })} />
          <label className="check">
            <input type="checkbox" checked={hyp.is_root_cause_candidate} onChange={(e) => setHyp({ ...hyp, is_root_cause_candidate: e.target.checked })} /> кандидат в первопричину
          </label>
          <button
            disabled={!hyp.statement.trim()}
            onClick={async () => {
              const r = await act.run(() => api.post(`/investigations/${invId}/hypotheses`, hyp));
              if (r) {
                setHyp({ ...hyp, statement: "" });
                hyps.reload();
              }
            }}
          >
            Добавить
          </button>
        </div>
      </Card>
      {task && (
        <Modal title="Задача из расследования" onClose={() => setTask(null)}>
          <Field label="Тип">
            <Select value={task.type} onChange={(v) => setTask({ ...task, type: v })} options={["BUG", "IMPROVEMENT", "FEATURE"]} />
          </Field>
          <Field label="Название">
            <input value={task.title} onChange={(e) => setTask({ ...task, title: e.target.value })} />
          </Field>
          <Field label="Описание">
            <textarea value={task.description} onChange={(e) => setTask({ ...task, description: e.target.value })} />
          </Field>
          <Field label="Приоритет">
            <Select value={task.priority} onChange={(v) => setTask({ ...task, priority: v })} options={PRIORITIES} />
          </Field>
          <button
            onClick={async () => {
              const r = await act.run(() => api.post(`/investigations/${invId}/tasks`, task));
              if (r) nav(`/tasks/${r.task.id}`);
            }}
          >
            Создать
          </button>
        </Modal>
      )}
    </>
  );
}

function Reports({ invId }: { invId: string }) {
  const list = useLoad(() => api.get(`/investigations/${invId}/reports`), [invId]);
  const act = useAction();
  const [sel, setSel] = useState<any>(null);
  return (
    <Card
      title="Отчёты"
      actions={
        <>
          <button
            disabled={act.busy}
            onClick={async () => {
              await act.run(() => api.post(`/investigations/${invId}/reports`), "Черновик отчёта сформирован");
              list.reload();
            }}
          >
            Сформировать отчёт
          </button>
          <button
            className="secondary"
            disabled={act.busy}
            onClick={async () => {
              await act.run(() => api.post(`/investigations/${invId}/reports/finalize`), "Отчёт зафиксирован");
              list.reload();
            }}
          >
            Зафиксировать последний
          </button>
        </>
      }
    >
      <ErrorBox error={act.error || list.error} />
      <Notice text={act.notice} />
      <Table
        rows={list.data?.items}
        empty="Отчётов нет"
        columns={[
          { key: "version", title: "Версия", render: (r: any) => <a href="#" onClick={(e) => { e.preventDefault(); setSel(r); }}>v{r.version}</a> },
          { key: "status", title: "Статус", render: (r: any) => <Badge value={r.status} /> },
          { key: "generated_by_kind", title: "Создан" },
          { key: "content_hash", title: "Хэш", render: (r: any) => <span className="mono small">{r.content_hash?.slice(0, 12)}</span> },
          { key: "created_at", title: "Когда", render: (r: any) => fmtDate(r.created_at) },
        ]}
      />
      {sel && (
        <Modal title={`Отчёт v${sel.version}`} onClose={() => setSel(null)}>
          {sel.markdown ? <pre className="section-body">{sel.markdown}</pre> : <JsonView value={sel.content} />}
        </Modal>
      )}
    </Card>
  );
}

export function ConnectionsPage() {
  const [pid, setPid] = useState(localStorage.getItem("pam.project") ?? "");
  const systems = useLoad(() => api.get("/connectors/systems"), []);
  const conns = useLoad(() => (pid ? api.get(`/connectors/connections?project_id=${pid}`) : Promise.resolve({ items: [] })), [pid]);
  const act = useAction();
  const [form, setForm] = useState<any>(null);
  return (
    <Page title="Интеграции (read-only подключения)" actions={pid && <button onClick={() => setForm({ system: "AMOCRM", name: "", base_url: "", auth_kind: "API_TOKEN", token: "", rate_limit_per_sec: 2 })}>Новое подключение</button>}>
      <div className="filters">
        <ProjectPicker value={pid} onChange={setPid} allowAll={false} />
      </div>
      <ErrorBox error={act.error || conns.error} />
      <Notice text={act.notice} />
      <Card>
        <Table
          rows={conns.data?.items}
          empty="Подключений нет"
          columns={[
            { key: "name", title: "Название" },
            { key: "system", title: "Система" },
            { key: "base_url", title: "URL", render: (c: any) => c.base_url ?? "—" },
            { key: "auth_kind", title: "Авторизация" },
            { key: "has_secret", title: "Секрет", render: (c: any) => (c.has_secret ? "сохранён (зашифрован)" : "—") },
            { key: "status", title: "Статус", render: (c: any) => <Badge value={c.status} /> },
            { key: "last_health_status", title: "Проверка", render: (c: any) => <Badge value={c.last_health_status} title={fmtDate(c.last_health_at)} /> },
            {
              key: "a",
              title: "",
              render: (c: any) => (
                <div className="actions">
                  <button
                    className="ghost small"
                    onClick={async () => {
                      const r = await act.run(() => api.post(`/connectors/connections/${c.id}/health-check`));
                      if (r) conns.reload();
                    }}
                  >
                    Проверить
                  </button>
                  <button className="ghost small" onClick={() => setForm({ ...c, token: "" })}>
                    Изменить
                  </button>
                </div>
              ),
            },
          ]}
        />
      </Card>
      <p className="muted small">Подключения используются только для чтения (GET). Токены хранятся зашифрованными и никогда не показываются повторно.</p>
      {form && (
        <Modal title={form.id ? "Подключение" : "Новое подключение"} onClose={() => setForm(null)}>
          <Field label="Система">
            <Select value={form.system} onChange={(v) => setForm({ ...form, system: v })} options={(systems.data?.items ?? []).map((s: any) => ({ value: s.code, label: s.name }))} />
          </Field>
          <Field label="Название">
            <input value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} />
          </Field>
          <Field label="Base URL (https)" hint="amoCRM: только адрес аккаунта, например https://ltckz.amocrm.ru (ссылка на страницу внутри amoCRM будет обрезана автоматически) · Hollyhop: адрес школы, например https://ваша-школа.t8s.ru · HeadHunter: https://api.hh.ru">
            <input value={form.base_url ?? ""} onChange={(e) => setForm({ ...form, base_url: e.target.value })} />
          </Field>
          <Field label="Авторизация">
            <Select value={form.auth_kind} onChange={(v) => setForm({ ...form, auth_kind: v })} options={["API_TOKEN", "OAUTH2", "NONE"]} />
          </Field>
          <Field
            label={form.id ? "Новый токен (оставьте пустым, чтобы не менять)" : "Токен"}
            hint={form.system === "AMOCRM" ? "amoCRM: вставьте долгосрочный токен интеграции. ID интеграции (client_id) и секретный ключ не нужны." : form.system === "HOLLIHOP" ? "Hollyhop: ключ API (authkey) из Настройки → Интеграция → API." : undefined}
          >
            <input type="password" autoComplete="off" value={form.token} onChange={(e) => setForm({ ...form, token: e.target.value })} />
          </Field>
          <Field label="Лимит запросов в секунду">
            <input type="number" step="0.5" min={0.1} value={form.rate_limit_per_sec} onChange={(e) => setForm({ ...form, rate_limit_per_sec: Number(e.target.value) })} />
          </Field>
          {form.id && (
            <Field label="Статус">
              <Select value={form.status} onChange={(v) => setForm({ ...form, status: v })} options={["ACTIVE", "DISABLED"]} />
            </Field>
          )}
          <button
            disabled={act.busy || !form.name}
            onClick={async () => {
              const body = { project_id: pid, system: form.system, name: form.name, base_url: form.base_url, auth_kind: form.auth_kind, token: form.token, rate_limit_per_sec: form.rate_limit_per_sec, status: form.status };
              const r = await act.run(() => (form.id ? api.patch(`/connectors/connections/${form.id}`, body) : api.post("/connectors/connections", body)), "Сохранено");
              if (r) {
                setForm(null);
                conns.reload();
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
