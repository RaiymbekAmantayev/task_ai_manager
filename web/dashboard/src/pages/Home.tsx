import { api, fmtDate, usd } from "../api";
import { useAuth } from "../auth";
import { Link } from "react-router-dom";
import { label } from "../labels";
import { Badge, Card, L, Meter, Page, Stat, Table, useLoad } from "../ui";

function Onboarding() {
  const projects = useLoad(() => api.get("/projects"), []);
  const services = useLoad(() => api.get("/support/services"), []);
  const customers = useLoad(() => api.get("/customers"), []);
  const users = useLoad(() => api.get("/users"), []);
  const ai = useLoad(() => api.get("/ai/status"), []);
  if (!projects.data || !services.data || !customers.data || !ai.data) return null;
  const svcs: any[] = services.data.items ?? [];
  const steps: [boolean, string, string, string, string][] = [
    [ai.data.mode === "AI_AVAILABLE", "AI подключён", "Ключ Claude указан в .env и AI включён. Без AI система тоже работает, но без подсказок и автоответов.", "/ai", "AI и бюджет"],
    [(projects.data.items ?? []).length > 0, "Создайте проект", "Проект — это система, которую вы разрабатываете (например, CRM для клиента).", "/projects", "Проекты"],
    [svcs.some((x) => x.doc_count > 0), "Расскажите AI о сервисах", "Добавьте сервисы, с которыми работаете, и загрузите тарифы, инструкции, FAQ — AI будет по ним отвечать клиентам.", "/services", "Сервисы"],
    [svcs.some((x) => x.ai_studied_at), "Попросите AI изучить материалы", "AI составит обзор и частые вопросы и покажет, чего не хватает.", "/services", "Сервисы"],
    [(customers.data.items ?? []).length > 0, "Добавьте заказчиков", "Укажите Telegram ID контактов — бот узнает их, сможет отвечать и присылать ТЗ на утверждение.", "/customers", "Заказчики"],
    [(users.data?.items ?? []).length > 1, "Пригласите команду", "Разработчики и менеджеры получают доступ по приглашению через Telegram.", "/users", "Пользователи"],
  ];
  const done = steps.filter((x) => x[0]).length;
  if (done === steps.length) return null;
  return (
    <Card title={`С чего начать · ${done} из ${steps.length}`}>
      <ol className="steps">
        {steps.map(([ok, title, desc, to, btn], i) => (
          <li key={title} className={ok ? "done" : ""}>
            <span className="step-mark">{ok ? "✓" : i + 1}</span>
            <div style={{ flex: 1 }}>
              <div className="step-title">{title}</div>
              <div className="step-desc">{desc}</div>
            </div>
            {!ok && (
              <Link to={to}>
                <button className="secondary small">{btn} →</button>
              </Link>
            )}
          </li>
        ))}
      </ol>
    </Card>
  );
}

function WaitingChats() {
  const chats = useLoad(() => api.get("/conversations?kind=NEEDS_REPLY&limit=8"), []);
  const items: any[] = chats.data?.items ?? [];
  return (
    <Card title="Клиенты ждут ответа" actions={<L to="/conversations">Все переписки</L>}>
      <Table
        rows={chats.data ? items : undefined}
        empty="Все вопросы закрыты"
        rowKey={(c: any) => String(c.chat_id)}
        columns={[
          { key: "name", title: "Кто", render: (c: any) => <L to={`/conversations?chat=${c.chat_id}`}>{c.contact_name || c.user_name || c.display_name || c.chat_id}</L> },
          { key: "last_text", title: "Последнее сообщение", render: (c: any) => <span className="small">{c.last_text}</span> },
          { key: "last_message_at", title: "Когда", render: (c: any) => fmtDate(c.last_message_at) },
        ]}
      />
    </Card>
  );
}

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
          AI: <strong>{label(ai.data.mode)}</strong> ({ai.data.reason}). Система работает без AI: задачи, согласование ТЗ и расследования доступны, но подсказок и автоответов клиентам нет.
        </div>
      )}
      {me?.is_owner && <Onboarding />}
      <div className="quick" style={{ marginBottom: 16 }}>
        <Link to="/tasks"><button className="secondary">Задачи</button></Link>
        {me?.is_owner && <Link to="/conversations"><button className="secondary">Переписки</button></Link>}
        {me?.is_owner && <Link to="/services"><button className="secondary">Сервисы и AI-ответы</button></Link>}
        {can("can_view_tasks") && <Link to="/specifications"><button className="secondary">ТЗ</button></Link>}
      </div>
      <div className="grid stats">
        <Stat label="Мои задачи" value={myTasks.data?.items?.length ?? "…"} />
        <Stat label="ТЗ ждут заказчика" value={approvals.data?.items?.length ?? "…"} />
        <Stat label="AI" value={<Badge value={ai.data?.mode} />} sub={ai.data?.is_mock ? "тестовый провайдер (MOCK)" : ai.data?.provider === "ANTHROPIC" ? "Claude (Anthropic)" : ai.data?.provider} />
        {b && (
          <Stat
            label="AI-бюджет месяца"
            value={`${usd(b.period.spent_micro_usd)} / ${usd(b.period.total_limit_micro_usd)}`}
            sub={<Meter value={b.period.spent_micro_usd + b.period.reserved_micro_usd} max={b.period.total_limit_micro_usd} />}
          />
        )}
      </div>
      <div className="grid two">
        {me?.is_owner && <WaitingChats />}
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
