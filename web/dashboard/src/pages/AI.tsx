import { useState } from "react";
import { api, fmtDate, qs, usd } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, ErrorBox, Field, JsonView, KV, Meter, Modal, Notice, Page, Select, Stat, Table, Tabs, useAction, useLoad } from "../ui";
import { useProjects } from "./common";

const toMicro = (v: string) => Math.round(Number(v || 0) * 1_000_000);
const fromMicro = (m: number | null | undefined) => (m == null ? "" : String(m / 1_000_000));

/** AIPanel runs AI operations for one subject and shows suggestions that need a human decision. */
export function AIPanel({ subjectType, subjectId, operations }: { subjectType: string; subjectId: string; operations: string[] }) {
  const status = useLoad(() => api.get("/ai/status"), []);
  const sugg = useLoad(() => api.get(`/ai/suggestions?target_type=${subjectType}&target_id=${subjectId}`), [subjectType, subjectId]);
  const [op, setOp] = useState(operations[0]);
  const [priority, setPriority] = useState("P2");
  const [last, setLast] = useState<any>(null);
  const act = useAction();
  const available = status.data?.mode === "AI_AVAILABLE";

  const poll = async (queueId: string, n = 0) => {
    if (n > 40) return;
    try {
      const q = await api.get(`/ai/operations/${queueId}`);
      setLast((prev: any) => ({ ...prev, queue: q }));
      if (q.status === "DONE" || q.status === "FAILED" || q.status === "CANCELLED") {
        sugg.reload();
        return;
      }
    } catch {
      return;
    }
    setTimeout(() => poll(queueId, n + 1), 2500);
  };

  return (
    <Card title="AI-ассистент">
      {!available && (
        <div className="alert warn">
          AI сейчас недоступен ({status.data?.mode}{status.data?.reason ? `: ${status.data.reason}` : ""}). Всё можно сделать вручную — AI только помогает и никогда не принимает решений за человека.
        </div>
      )}
      <ErrorBox error={act.error} />
      <div className="row">
        <Select value={op} onChange={setOp} options={operations} />
        <Select value={priority} onChange={setPriority} options={["P1", "P2", "P3"]} />
        <button
          disabled={act.busy || !status.data || status.data.mode === "AI_DISABLED"}
          onClick={async () => {
            const r = await act.run(() => api.post("/ai/operations", { operation: op, subject_type: subjectType, subject_id: subjectId, priority }));
            if (r) {
              setLast({ result: r });
              poll(r.queue_id);
            }
          }}
        >
          Запустить
        </button>
      </div>
      {last?.result && (
        <p className="muted small">
          В очереди: модель {last.result.model}, оценка ≈ ${last.result.estimated_cost_usd?.toFixed(4)}
          {last.result.deduplicated && " (такой запрос уже есть — повтор не создан)"}
          {last.result.limitation && ` · ${last.result.limitation}`}
          {last.queue && (
            <>
              {" "}
              · статус <Badge value={last.queue.status} /> {last.queue.last_error && <span>· {last.queue.last_error}</span>}
            </>
          )}
        </p>
      )}
      <h3>Предложения AI (требуют решения человека)</h3>
      <Table
        rows={sugg.data?.items}
        empty="Предложений нет"
        columns={[
          { key: "created_at", title: "Когда", render: (s: any) => fmtDate(s.created_at) },
          { key: "status", title: "Статус", render: (s: any) => <Badge value={s.status} /> },
          { key: "is_test", title: "", render: (s: any) => (s.is_test ? <Badge value="MOCK" title="Тестовый провайдер" /> : "") },
          { key: "payload", title: "Содержимое", render: (s: any) => <details><summary>показать</summary><JsonView value={s.payload} /></details> },
          {
            key: "a",
            title: "",
            render: (s: any) =>
              s.status === "PROPOSED" && (
                <div className="actions">
                  <button
                    className="small"
                    onClick={async () => {
                      await act.run(() => api.post(`/ai/suggestions/${s.id}/accept`), "Предложение принято");
                      sugg.reload();
                    }}
                  >
                    Принять
                  </button>
                  <button
                    className="ghost small"
                    onClick={async () => {
                      await act.run(() => api.post(`/ai/suggestions/${s.id}/reject`));
                      sugg.reload();
                    }}
                  >
                    Отклонить
                  </button>
                </div>
              ),
          },
        ]}
      />
    </Card>
  );
}

export function AIPage() {
  const [tab, setTab] = useState("budget");
  const status = useLoad(() => api.get("/ai/status"), []);
  const s = status.data;
  return (
    <Page title="AI и бюджет">
      {s && (
        <div className="grid stats">
          <Stat label="Режим" value={<Badge value={s.mode} />} sub={s.reason} />
          <Stat label="Провайдер" value={s.provider || "—"} sub={s.is_mock ? "MOCK — тестовый, без оплаты" : s.provider_health} />
          <Stat label="Circuit breaker" value={<Badge value={s.circuit_state} />} />
          <Stat label="Очередь" value={s.pending_queue} sub={s.opus_enabled ? "Opus включён" : "Opus выключен"} />
        </div>
      )}
      <Tabs
        active={tab}
        onChange={setTab}
        tabs={[
          { key: "budget", label: "Бюджет" },
          { key: "usage", label: "Расход" },
          { key: "runs", label: "Запросы" },
          { key: "queue", label: "Очередь" },
          { key: "models", label: "Модели и цены" },
          { key: "routes", label: "Маршрутизация" },
        ]}
      />
      {tab === "budget" && <BudgetTab onChange={status.reload} />}
      {tab === "usage" && <UsageTab />}
      {tab === "runs" && <RunsTab />}
      {tab === "queue" && <QueueTab />}
      {tab === "models" && <ModelsTab />}
      {tab === "routes" && <RoutesTab />}
    </Page>
  );
}

function BudgetTab({ onChange }: { onChange: () => void }) {
  const { can, me } = useAuth();
  const b = useLoad(() => api.get("/ai/budget"), []);
  const users = useLoad(() => (can("can_manage_users") ? api.get("/users?status=ACTIVE") : Promise.resolve({ items: [] })), []);
  const projects = useProjects();
  const act = useAction();
  const [edit, setEdit] = useState<any>(null);
  const [ub, setUb] = useState({ user_id: "", period_kind: "MONTHLY", limit: "" });
  const [pb, setPb] = useState({ project_id: "", limit: "" });
  const [ex, setEx] = useState({ max: "1", ttl_hours: 24, operation: "" });
  const manage = can("can_manage_ai_budget");
  if (!b.data) return <ErrorBox error={b.error} />;
  const v = b.data;
  const p = v.period;
  return (
    <>
      <ErrorBox error={act.error} />
      <Notice text={act.notice} />
      <Card title={`Период ${new Date(p.period_start).toLocaleDateString("ru-RU")} — ${new Date(p.period_end).toLocaleDateString("ru-RU")} (${p.timezone})`}>
        <div className="grid stats">
          <Stat label="Лимит" value={usd(p.total_limit_micro_usd)} />
          <Stat label="Потрачено" value={usd(p.spent_micro_usd)} />
          <Stat label="Зарезервировано" value={usd(p.reserved_micro_usd)} />
          <Stat label="Осталось" value={usd(v.remaining_micro_usd)} sub={`${v.used_percent.toFixed(1)}% использовано`} />
        </div>
        <Meter value={p.spent_micro_usd + p.reserved_micro_usd} max={p.total_limit_micro_usd} />
        <p className="muted small">
          Пороги уведомлений: {v.thresholds.join("%, ")}%. При 80% — блок P3 и сложных не-P1 запросов, при 90% — только P1, при 100% — платные запросы остановлены. Лимит не превышается никогда.
        </p>
        <Table
          rows={v.allocations}
          rowKey={(a: any) => a.category}
          columns={[
            { key: "category", title: "Категория" },
            { key: "limit", title: "Лимит", render: (a: any) => usd(a.limit_micro_usd) },
            { key: "spent", title: "Потрачено", render: (a: any) => usd(a.spent_micro_usd) },
            { key: "reserved", title: "Резерв", render: (a: any) => usd(a.reserved_micro_usd) },
            { key: "m", title: "", render: (a: any) => <Meter value={a.spent_micro_usd + a.reserved_micro_usd} max={a.limit_micro_usd} /> },
          ]}
        />
        {manage && (
          <button
            className="secondary"
            onClick={() =>
              setEdit({
                total: fromMicro(v.settings.monthly_limit_micro_usd),
                standard: fromMicro(v.settings.standard_share_micro_usd),
                complex: fromMicro(v.settings.complex_share_micro_usd),
                reserve: fromMicro(v.settings.reserve_share_micro_usd),
                daily: fromMicro(v.settings.daily_limit_micro_usd),
                phrase: "",
              })
            }
          >
            Изменить лимиты
          </button>
        )}
      </Card>

      <Card title="Настройки AI">
        <SettingsToggles settings={v.settings} canEdit={!!me?.is_owner || can("can_manage_ai_budget")} onDone={() => { b.reload(); onChange(); }} />
      </Card>

      <div className="grid two">
        <Card title="Лимиты пользователей">
          <Table
            rows={v.user_budgets}
            empty="Нет индивидуальных лимитов"
            columns={[
              { key: "user_name", title: "Пользователь" },
              { key: "period_kind", title: "Период" },
              { key: "limit", title: "Лимит", render: (u: any) => usd(u.limit_micro_usd) },
              { key: "scope", title: "Модель / операция", render: (u: any) => [u.model_id, u.operation].filter(Boolean).join(" / ") || "все" },
            ]}
          />
          {manage && (
            <div className="row">
              <Select value={ub.user_id} onChange={(x) => setUb({ ...ub, user_id: x })} placeholder="Пользователь" options={(users.data?.items ?? []).map((u: any) => ({ value: u.id, label: u.display_name }))} />
              <Select value={ub.period_kind} onChange={(x) => setUb({ ...ub, period_kind: x })} options={["DAILY", "MONTHLY"]} />
              <input placeholder="$ (пусто = удалить)" value={ub.limit} onChange={(e) => setUb({ ...ub, limit: e.target.value })} />
              <button
                className="secondary"
                disabled={!ub.user_id}
                onClick={async () => {
                  await act.run(() => api.put(`/ai/budget/users/${ub.user_id}`, { period_kind: ub.period_kind, limit_micro_usd: ub.limit === "" ? null : toMicro(ub.limit) }), "Лимит сохранён");
                  b.reload();
                }}
              >
                Сохранить
              </button>
            </div>
          )}
        </Card>
        <Card title="Лимиты проектов">
          <Table
            rows={v.project_budgets}
            rowKey={(x: any) => x.project_id}
            empty="Нет лимитов по проектам"
            columns={[
              { key: "name", title: "Проект" },
              { key: "limit", title: "Лимит", render: (x: any) => usd(x.limit_micro_usd) },
              { key: "spent", title: "Потрачено", render: (x: any) => usd(x.spent_micro_usd) },
            ]}
          />
          {manage && (
            <div className="row">
              <Select value={pb.project_id} onChange={(x) => setPb({ ...pb, project_id: x })} placeholder="Проект" options={(projects.data ?? []).map((x: any) => ({ value: x.id, label: x.name }))} />
              <input placeholder="$ в месяц (пусто = удалить)" value={pb.limit} onChange={(e) => setPb({ ...pb, limit: e.target.value })} />
              <button
                className="secondary"
                disabled={!pb.project_id}
                onClick={async () => {
                  await act.run(() => api.put(`/ai/budget/projects/${pb.project_id}`, { limit_micro_usd: pb.limit === "" ? null : toMicro(pb.limit) }), "Лимит сохранён");
                  b.reload();
                }}
              >
                Сохранить
              </button>
            </div>
          )}
        </Card>
      </div>

      <Card title="Разовые исключения (сверх лимита категории, но не сверх общего лимита)">
        <Table
          rows={v.exceptions}
          empty="Исключений нет"
          columns={[
            { key: "operation", title: "Операция", render: (x: any) => x.operation ?? "любая" },
            { key: "max", title: "Максимум", render: (x: any) => usd(x.max_micro_usd) },
            { key: "used", title: "Использовано", render: (x: any) => (x.used_by_run_id ? "да" : "нет") },
            { key: "expires_at", title: "Истекает", render: (x: any) => fmtDate(x.expires_at) },
          ]}
        />
        {manage && (
          <div className="row">
            <input placeholder="Операция (пусто = любая)" value={ex.operation} onChange={(e) => setEx({ ...ex, operation: e.target.value })} />
            <input placeholder="max $" value={ex.max} onChange={(e) => setEx({ ...ex, max: e.target.value })} />
            <input type="number" value={ex.ttl_hours} onChange={(e) => setEx({ ...ex, ttl_hours: Number(e.target.value) })} />
            <button
              className="secondary"
              onClick={async () => {
                await act.run(() => api.post("/ai/budget/exceptions", { operation: ex.operation || null, max_micro_usd: toMicro(ex.max), ttl_hours: ex.ttl_hours }), "Исключение выдано");
                b.reload();
              }}
            >
              Выдать
            </button>
          </div>
        )}
      </Card>

      {edit && (
        <Modal title="Лимиты AI-бюджета" onClose={() => setEdit(null)}>
          <ErrorBox error={act.error} />
          <div className="row">
            <Field label="Всего, $/мес">
              <input value={edit.total} onChange={(e) => setEdit({ ...edit, total: e.target.value })} />
            </Field>
            <Field label="Дневной лимит, $">
              <input value={edit.daily} onChange={(e) => setEdit({ ...edit, daily: e.target.value })} placeholder="нет" />
            </Field>
          </div>
          <div className="row">
            <Field label="STANDARD, $">
              <input value={edit.standard} onChange={(e) => setEdit({ ...edit, standard: e.target.value })} />
            </Field>
            <Field label="COMPLEX, $">
              <input value={edit.complex} onChange={(e) => setEdit({ ...edit, complex: e.target.value })} />
            </Field>
            <Field label="RESERVE, $">
              <input value={edit.reserve} onChange={(e) => setEdit({ ...edit, reserve: e.target.value })} />
            </Field>
          </div>
          <p className="muted small">Сумма категорий должна равняться общему лимиту. Сумма выше ${v.default_limit_micro_usd / 1_000_000} требует подтверждения владельца.</p>
          {toMicro(edit.total) > v.default_limit_micro_usd && (
            <Field label="Введите ПОДТВЕРЖДАЮ">
              <input value={edit.phrase} onChange={(e) => setEdit({ ...edit, phrase: e.target.value })} />
            </Field>
          )}
          <button
            disabled={act.busy}
            onClick={async () => {
              const above = toMicro(edit.total) > v.default_limit_micro_usd;
              const r = await act.run(() =>
                api.put("/ai/budget", {
                  total_limit_micro_usd: toMicro(edit.total),
                  standard_micro_usd: toMicro(edit.standard),
                  complex_micro_usd: toMicro(edit.complex),
                  reserve_micro_usd: toMicro(edit.reserve),
                  daily_limit_micro_usd: edit.daily === "" ? null : toMicro(edit.daily),
                  confirm_above_default: above,
                  confirmation_phrase: edit.phrase,
                }),
                "Лимиты сохранены",
              );
              if (r) {
                setEdit(null);
                b.reload();
              }
            }}
          >
            Сохранить
          </button>
        </Modal>
      )}
    </>
  );
}

function SettingsToggles({ settings, canEdit, onDone }: { settings: any; canEdit: boolean; onDone: () => void }) {
  const act = useAction();
  const save = async (patch: any) => {
    await act.run(() => api.put("/ai/settings", { ai_enabled: settings.ai_enabled, opus_enabled: settings.opus_enabled, ...patch }), "Сохранено");
    onDone();
  };
  return (
    <>
      <ErrorBox error={act.error} />
      <label className="check">
        <input type="checkbox" disabled={!canEdit} checked={settings.ai_enabled} onChange={(e) => save({ ai_enabled: e.target.checked })} />
        AI включён (если выключить — система полностью работает без AI)
      </label>
      <label className="check">
        <input type="checkbox" disabled={!canEdit} checked={settings.opus_enabled} onChange={(e) => save({ opus_enabled: e.target.checked })} />
        Разрешить сложную модель (Opus) для COMPLEX-операций
      </label>
    </>
  );
}

function UsageTab() {
  const [group, setGroup] = useState("day");
  const [range, setRange] = useState({ from: "", to: "" });
  const usage = useLoad(() => api.get("/ai/usage" + qs({ group_by: group, ...range })), [group, range.from, range.to]);
  const hist = useLoad(() => api.get("/ai/usage/history"), []);
  const rows = usage.data?.items ?? [];
  const max = Math.max(1, ...rows.map((r: any) => r.cost_micro_usd));
  return (
    <>
      <Card title="Расход">
        <div className="filters">
          <Select value={group} onChange={setGroup} options={[{ value: "day", label: "по дням" }, { value: "project", label: "по проектам" }, { value: "user", label: "по пользователям" }, { value: "operation", label: "по операциям" }, { value: "model", label: "по моделям" }, { value: "category", label: "по категориям" }]} />
          <input type="date" value={range.from} onChange={(e) => setRange({ ...range, from: e.target.value })} />
          <input type="date" value={range.to} onChange={(e) => setRange({ ...range, to: e.target.value })} />
        </div>
        <ErrorBox error={usage.error} />
        <Table
          rows={rows}
          rowKey={(r: any) => r.key}
          empty="Нет запросов за период"
          columns={[
            { key: "label", title: "Группа", render: (r: any) => r.label || r.key },
            { key: "requests", title: "Запросов" },
            { key: "input_tokens", title: "Вход, ток." },
            { key: "output_tokens", title: "Выход, ток." },
            { key: "cost", title: "Стоимость", render: (r: any) => usd(r.cost_micro_usd) },
            { key: "bar", title: "", render: (r: any) => <Meter value={r.cost_micro_usd} max={max} warnAt={2} dangerAt={2} /> },
          ]}
        />
      </Card>
      <Card title="История по месяцам">
        <Table
          rows={hist.data?.items}
          rowKey={(r: any) => r.period_start}
          columns={[
            { key: "period_start", title: "Месяц", render: (r: any) => new Date(r.period_start).toLocaleDateString("ru-RU", { month: "long", year: "numeric" }) },
            { key: "limit", title: "Лимит", render: (r: any) => usd(r.total_limit_micro_usd) },
            { key: "spent", title: "Потрачено", render: (r: any) => usd(r.spent_micro_usd) },
            { key: "requests", title: "Запросов" },
            { key: "status", title: "Статус", render: (r: any) => <Badge value={r.status} /> },
          ]}
        />
      </Card>
    </>
  );
}

function RunsTab() {
  const [f, setF] = useState({ operation: "", status: "" });
  const runs = useLoad(() => api.get("/ai/runs" + qs({ ...f, limit: 100 })), [f.operation, f.status]);
  const [sel, setSel] = useState<string | null>(null);
  const run = useLoad(() => (sel ? api.get(`/ai/runs/${sel}`) : Promise.resolve(null)), [sel]);
  return (
    <Card title="AI-запросы">
      <div className="filters">
        <input placeholder="операция" value={f.operation} onChange={(e) => setF({ ...f, operation: e.target.value })} />
        <Select value={f.status} onChange={(v) => setF({ ...f, status: v })} options={["RESERVED", "RUNNING", "SUCCEEDED", "FAILED", "CANCELLED", "REJECTED_BUDGET", "STALE_RESERVATION"]} placeholder="Любой статус" />
      </div>
      <ErrorBox error={runs.error} />
      <Table
        rows={runs.data?.items}
        empty="Запросов нет"
        columns={[
          { key: "created_at", title: "Когда", render: (r: any) => <a href="#" onClick={(e) => { e.preventDefault(); setSel(r.id); }}>{fmtDate(r.created_at)}</a> },
          { key: "operation", title: "Операция" },
          { key: "model", title: "Модель" },
          { key: "budget_category", title: "Категория" },
          { key: "priority", title: "P", render: (r: any) => <Badge value={r.priority} /> },
          { key: "status", title: "Статус", render: (r: any) => <Badge value={r.status} title={r.error_message ?? r.rejection_reason ?? ""} /> },
          { key: "tokens", title: "Токены", render: (r: any) => (r.input_tokens != null ? `${r.input_tokens} / ${r.output_tokens}` : "—") },
          { key: "cost", title: "Стоимость", render: (r: any) => usd(r.actual_micro_usd ?? r.reserved_micro_usd) },
          { key: "esc", title: "", render: (r: any) => (r.parent_run_id ? <Badge value="ESCALATED" title={r.escalation_reason ?? ""} /> : r.is_test ? <Badge value="MOCK" /> : "") },
        ]}
      />
      {sel && run.data && (
        <Modal title="AI-запрос" onClose={() => setSel(null)}>
          <KV
            items={[
              ["Статус", <Badge value={run.data.status} />],
              ["Модель", run.data.model],
              ["Длительность", run.data.duration_ms != null ? `${run.data.duration_ms} мс` : "—"],
              ["Request ID", run.data.request_id ?? "—"],
              ["Ошибка", run.data.error_message ?? run.data.rejection_reason ?? "—"],
              ["Эскалация", run.data.escalation_reason ?? "—"],
            ]}
          />
          <h3>Использованный контекст (manifest)</h3>
          <JsonView value={run.data.context_manifest} />
        </Modal>
      )}
    </Card>
  );
}

function QueueTab() {
  const [status, setStatus] = useState("");
  const q = useLoad(() => api.get("/ai/queue" + qs({ status, limit: 100 })), [status]);
  return (
    <Card title="Очередь AI" actions={<button className="ghost small" onClick={q.reload}>Обновить</button>}>
      <div className="filters">
        <Select value={status} onChange={setStatus} options={["PENDING", "RUNNING", "WAITING_FALLBACK", "DONE", "FAILED", "CANCELLED"]} placeholder="Любой статус" />
      </div>
      <Table
        rows={q.data?.items}
        empty="Очередь пуста"
        columns={[
          { key: "created_at", title: "Создано", render: (x: any) => fmtDate(x.created_at) },
          { key: "operation", title: "Операция" },
          { key: "subject_type", title: "Объект" },
          { key: "priority", title: "P", render: (x: any) => <Badge value={x.priority} /> },
          { key: "status", title: "Статус", render: (x: any) => <Badge value={x.status} /> },
          { key: "attempts", title: "Попыток" },
          { key: "run_at", title: "Следующая попытка", render: (x: any) => fmtDate(x.run_at) },
          { key: "last_error", title: "Ошибка", render: (x: any) => x.last_error ?? "—" },
        ]}
      />
    </Card>
  );
}

function ModelsTab() {
  const { can } = useAuth();
  const models = useLoad(() => api.get("/ai/models"), []);
  const act = useAction();
  const [edit, setEdit] = useState<any>(null);
  const per = (m: number | undefined) => (m == null ? "—" : `$${(m / 1_000_000).toFixed(2)}`);
  return (
    <Card title="Модели и цены (за 1M токенов)">
      <ErrorBox error={act.error || models.error} />
      <Notice text={act.notice} />
      <Table
        rows={models.data?.items}
        columns={[
          { key: "id", title: "Модель", render: (m: any) => <span className="mono">{m.id}</span> },
          { key: "tier", title: "Уровень" },
          { key: "in", title: "Вход", render: (m: any) => per(m.pricing?.input_per_mtok_micro_usd) },
          { key: "out", title: "Выход", render: (m: any) => per(m.pricing?.output_per_mtok_micro_usd) },
          { key: "cw", title: "Запись кэша", render: (m: any) => per(m.pricing?.cache_write_per_mtok_micro_usd) },
          { key: "cr", title: "Чтение кэша", render: (m: any) => per(m.pricing?.cache_read_per_mtok_micro_usd) },
          { key: "enabled", title: "Вкл.", render: (m: any) => (m.enabled ? "да" : "нет") },
          {
            key: "e",
            title: "",
            render: (m: any) =>
              can("can_manage_ai_budget") && (
                <button
                  className="ghost small"
                  onClick={() =>
                    setEdit({
                      id: m.id,
                      input: fromMicro(m.pricing?.input_per_mtok_micro_usd),
                      output: fromMicro(m.pricing?.output_per_mtok_micro_usd),
                      cw: fromMicro(m.pricing?.cache_write_per_mtok_micro_usd),
                      cr: fromMicro(m.pricing?.cache_read_per_mtok_micro_usd),
                    })
                  }
                >
                  Цена
                </button>
              ),
          },
        ]}
      />
      <p className="muted small">Цены хранятся с историей: при изменении прошлые расчёты не пересчитываются. Сверяйте с официальным прайсом провайдера.</p>
      {edit && (
        <Modal title={`Цены ${edit.id}`} onClose={() => setEdit(null)}>
          {(["input", "output", "cw", "cr"] as const).map((k) => (
            <Field key={k} label={{ input: "Вход, $/1M", output: "Выход, $/1M", cw: "Запись кэша, $/1M", cr: "Чтение кэша, $/1M" }[k]}>
              <input value={edit[k]} onChange={(e) => setEdit({ ...edit, [k]: e.target.value })} />
            </Field>
          ))}
          <button
            onClick={async () => {
              const r = await act.run(
                () =>
                  api.put(`/ai/models/${encodeURIComponent(edit.id)}/pricing`, {
                    input_per_mtok_micro_usd: toMicro(edit.input),
                    output_per_mtok_micro_usd: toMicro(edit.output),
                    cache_write_per_mtok_micro_usd: edit.cw === "" ? null : toMicro(edit.cw),
                    cache_read_per_mtok_micro_usd: edit.cr === "" ? null : toMicro(edit.cr),
                    source: "OWNER_MANUAL",
                  }),
                "Цена обновлена",
              );
              if (r) {
                setEdit(null);
                models.reload();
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

function RoutesTab() {
  const { can } = useAuth();
  const routes = useLoad(() => api.get("/ai/routes"), []);
  const act = useAction();
  const manage = can("can_manage_ai_budget");
  const update = async (r: any, patch: any) => {
    await act.run(() =>
      api.put(`/ai/routes/${r.operation}`, {
        default_tier: r.default_tier,
        escalation_allowed: r.escalation_allowed,
        default_priority: r.default_priority,
        max_output_tokens: r.max_output_tokens,
        enabled: r.enabled,
        ...patch,
      }),
    );
    routes.reload();
  };
  return (
    <Card title="Маршрутизация операций">
      <ErrorBox error={act.error || routes.error} />
      <Table
        rows={routes.data?.items}
        rowKey={(r: any) => r.operation}
        columns={[
          { key: "operation", title: "Операция" },
          { key: "default_tier", title: "Уровень", render: (r: any) => (manage ? <Select value={r.default_tier} onChange={(v) => update(r, { default_tier: v })} options={["STANDARD", "COMPLEX"]} /> : r.default_tier) },
          { key: "escalation_allowed", title: "Эскалация", render: (r: any) => <input type="checkbox" disabled={!manage} checked={r.escalation_allowed} onChange={(e) => update(r, { escalation_allowed: e.target.checked })} /> },
          { key: "default_priority", title: "Приоритет", render: (r: any) => (manage ? <Select value={r.default_priority} onChange={(v) => update(r, { default_priority: v })} options={["P1", "P2", "P3"]} /> : r.default_priority) },
          { key: "max_output_tokens", title: "Макс. выход" },
          { key: "enabled", title: "Вкл.", render: (r: any) => <input type="checkbox" disabled={!manage} checked={r.enabled} onChange={(e) => update(r, { enabled: e.target.checked })} /> },
        ]}
      />
    </Card>
  );
}
