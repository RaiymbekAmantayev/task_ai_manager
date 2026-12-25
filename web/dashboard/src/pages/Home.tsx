import { api, fmtDate, usd } from "../api";
import { useAuth } from "../auth";
import { Badge, Card, L, Meter, Page, Stat, Table, useLoad } from "../ui";

export function HomePage() {
  const { me, can } = useAuth();
  const myTasks = useLoad(() => api.get("/tasks?mine=true&limit=10"), []);
  const ai = useLoad(() => api.get("/ai/status"), []);
  const budget = useLoad(() => (can("can_view_ai_usage") ? api.get("/ai/budget") : Promise.resolve(null)), []);
  const approvals = useLoad(() => api.get("/customer-approvals?status=PENDING&limit=10"), []);
  const notes = useLoad(() => api.get("/notifications?limit=8"), []);
  const b = budget.data;

  return (
    <Page title={`Здравствуйте, ${me?.user.display_name ?? ""}`}>
      {ai.data && ai.data.mode !== "AI_AVAILABLE" && (
        <div className="alert warn">
          AI: <strong>{ai.data.mode}</strong> — {ai.data.reason}. Система работает в Fallback Mode: задачи, согласование ТЗ и расследования доступны без AI.
        </div>
      )}
      <div className="grid stats">
        <Stat label="Мои задачи" value={myTasks.data?.items?.length ?? "…"} />
        <Stat label="ТЗ ждут заказчика" value={approvals.data?.items?.length ?? "…"} />
        <Stat label="AI" value={<Badge value={ai.data?.mode} />} sub={ai.data?.is_mock ? "тестовый провайдер (MOCK)" : ai.data?.provider} />
        {b && (
          <Stat
            label="AI-бюджет месяца"
            value={`${usd(b.period.spent_micro_usd)} / ${usd(b.period.total_limit_micro_usd)}`}
            sub={<Meter value={b.period.spent_micro_usd + b.period.reserved_micro_usd} max={b.period.total_limit_micro_usd} />}
          />
        )}
      </div>
      <div className="grid two">
        <Card title="Мои задачи" actions={<L to="/tasks">Все задачи</L>}>
          <Table
            rows={myTasks.data?.items}
            empty="Нет задач"
            columns={[
              { key: "key", title: "Ключ", render: (t: any) => <L to={`/tasks/${t.id}`}>{t.key}</L> },
              { key: "title", title: "Название" },
              { key: "status", title: "Статус", render: (t: any) => <Badge value={t.status} /> },
            ]}
          />
        </Card>
        <Card title="Ожидают решения заказчика" actions={<L to="/customer-approvals">Все</L>}>
          <Table
            rows={approvals.data?.items}
            empty="Нет ожидающих согласований"
            columns={[
              { key: "spec_title", title: "ТЗ", render: (a: any) => <L to={`/customer-approvals/${a.id}`}>{a.spec_title} v{a.version_number}</L> },
              { key: "contact_name", title: "Контакт" },
              { key: "submitted_at", title: "Отправлено", render: (a: any) => fmtDate(a.submitted_at) },
            ]}
          />
        </Card>
        <Card title="Последние уведомления" actions={<L to="/notifications">Все</L>}>
          <Table
            rows={notes.data?.items}
            empty="Нет уведомлений"
            columns={[
              { key: "title", title: "Событие", render: (n: any) => (n.link_url ? <a href={n.link_url}>{n.title}</a> : n.title) },
              { key: "created_at", title: "Когда", render: (n: any) => fmtDate(n.created_at) },
            ]}
          />
        </Card>
      </div>
    </Page>
  );
}
