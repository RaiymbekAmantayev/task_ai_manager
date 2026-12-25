import { NavLink, Navigate, Route, Routes, useLocation } from "react-router-dom";
import { useAuth } from "./auth";
import { useLoad } from "./ui";
import { api } from "./api";
import { label } from "./labels";
import { ConversationsPage } from "./pages/Conversations";
import { ServicesPage, ServicePage } from "./pages/Services";
import { LoginPage } from "./pages/Login";
import { ReviewPage } from "./pages/Review";
import { HomePage } from "./pages/Home";
import { ProjectsPage, ProjectPage, KanbanPage } from "./pages/Projects";
import { TasksPage, TaskPage } from "./pages/Tasks";
import { RequestsPage, RequestPage } from "./pages/Requirements";
import { SpecsPage, SpecPage } from "./pages/Specs";
import { CustomerApprovalsPage, CustomerApprovalPage, CustomersPage, CustomerPage } from "./pages/Customers";
import { InvestigationsPage, InvestigationPage, ConnectionsPage } from "./pages/Investigations";
import { ChangesPage, ApprovalsPage, ApprovalPage, DevOpsPage } from "./pages/Ops";
import { AIPage } from "./pages/AI";
import { UsersPage, NotificationsPage, AuditPage, SystemPage, KnowledgePage, RepositoriesPage } from "./pages/Admin";

type NavItem = [to: string, label: string, show: boolean, badge?: number];

function Nav() {
  const { me, logout, can } = useAuth();
  const owner = !!me?.is_owner;
  const status = useLoad(() => api.get("/ai/status"), []);
  const unread = useLoad(() => api.get("/notifications?unread=true&limit=1"), []);
  const waiting = useLoad(() => (owner ? api.get("/conversations?kind=NEEDS_REPLY&limit=200") : Promise.resolve(null)), [owner]);
  const needReply = waiting.data?.items?.length ?? 0;
  const groups: [string, NavItem[]][] = [
    ["", [["/", "Главная", true], ["/notifications", "Уведомления", true, unread.data?.unread]]],
    [
      "Работа",
      [
        ["/tasks", "Задачи", true],
        ["/projects", "Проекты", true],
        ["/requests", "Обращения заказчиков", can("can_view_tasks")],
        ["/specifications", "ТЗ", can("can_view_tasks")],
      ],
    ],
    [
      "Клиенты",
      [
        ["/conversations", "Переписки", owner, needReply],
        ["/services", "Сервисы и AI-ответы", owner],
        ["/customers", "Заказчики", can("can_view_project")],
        ["/customer-approvals", "Согласование ТЗ", can("can_view_tasks")],
      ],
    ],
    [
      "Разбор проблем",
      [
        ["/investigations", "Расследования", can("can_view_investigation")],
        ["/connections", "Подключения к системам", can("can_manage_integrations")],
      ],
    ],
    [
      "Разработка",
      [
        ["/knowledge", "База знаний проектов", can("can_view_project")],
        ["/repositories", "Репозитории", can("can_view_repository")],
        ["/changes", "Журнал изменений", can("can_view_tasks")],
        ["/approvals", "Подтверждение действий", can("can_approve_changes") || can("can_request_code_changes")],
        ["/devops", "Сервер", can("can_manage_servers") || can("can_execute_devops")],
      ],
    ],
    [
      "Управление",
      [
        ["/ai", "AI и бюджет", can("can_view_ai_usage")],
        ["/users", "Пользователи", can("can_manage_users")],
        ["/audit", "Журнал действий", owner || can("can_manage_users")],
        ["/system", "Система", true],
      ],
    ],
  ];
  const mode = status.data?.mode;
  return (
    <aside className="sidebar">
      <div className="brand">
        AI Dev Manager
        <small>
          {me?.user.display_name} · {label(me?.user.role)}
        </small>
      </div>
      <nav className="nav">
        {groups.map(([title, items]) => {
          const visible = items.filter((i) => i[2]);
          if (visible.length === 0) return null;
          return (
            <div key={title || "main"}>
              {title && <div className="nav-group">{title}</div>}
              {visible.map(([to, text, , badge]) => (
                <NavLink key={to} to={to} end={to === "/"}>
                  {text}
                  {!!badge && <span className="nav-count">{badge}</span>}
                </NavLink>
              ))}
            </div>
          );
        })}
      </nav>
      <div className="sidebar-foot">
        <span className={"dot " + (mode === "AI_AVAILABLE" ? "ok" : mode ? "warn" : "")} />
        <span title={status.data?.reason}>{mode ? label(mode) : "AI: …"}</span>
        <br />
        <button className="ghost small" onClick={logout}>
          Выйти
        </button>
      </div>
    </aside>
  );
}

export function App() {
  const { me, loading } = useAuth();
  const loc = useLocation();
  if (loc.pathname.startsWith("/review/")) {
    return (
      <Routes>
        <Route path="/review/:token" element={<ReviewPage />} />
      </Routes>
    );
  }
  if (loading) return <div className="center-screen muted">Загрузка…</div>;
  if (!me) {
    return (
      <Routes>
        <Route path="/login" element={<LoginPage />} />
        <Route path="*" element={<Navigate to="/login" replace />} />
      </Routes>
    );
  }
  return (
    <div className="layout">
      <Nav />
      <main className="main">
        <Routes>
          <Route path="/" element={<HomePage />} />
          <Route path="/login" element={<Navigate to="/" replace />} />
          <Route path="/projects" element={<ProjectsPage />} />
          <Route path="/projects/:id" element={<ProjectPage />} />
          <Route path="/projects/:id/kanban" element={<KanbanPage />} />
          <Route path="/tasks" element={<TasksPage />} />
          <Route path="/tasks/:id" element={<TaskPage />} />
          <Route path="/requests" element={<RequestsPage />} />
          <Route path="/requests/:id" element={<RequestPage />} />
          <Route path="/specifications" element={<SpecsPage />} />
          <Route path="/specifications/:id" element={<SpecPage />} />
          <Route path="/customer-approvals" element={<CustomerApprovalsPage />} />
          <Route path="/customer-approvals/:id" element={<CustomerApprovalPage />} />
          <Route path="/conversations" element={<ConversationsPage />} />
          <Route path="/services" element={<ServicesPage />} />
          <Route path="/services/:id" element={<ServicePage />} />
          <Route path="/customers" element={<CustomersPage />} />
          <Route path="/customers/:id" element={<CustomerPage />} />
          <Route path="/investigations" element={<InvestigationsPage />} />
          <Route path="/investigations/:id" element={<InvestigationPage />} />
          <Route path="/connections" element={<ConnectionsPage />} />
          <Route path="/knowledge" element={<KnowledgePage />} />
          <Route path="/repositories" element={<RepositoriesPage />} />
          <Route path="/changes" element={<ChangesPage />} />
          <Route path="/approvals" element={<ApprovalsPage />} />
          <Route path="/approvals/:id" element={<ApprovalPage />} />
          <Route path="/devops" element={<DevOpsPage />} />
          <Route path="/ai" element={<AIPage />} />
          <Route path="/users" element={<UsersPage />} />
          <Route path="/notifications" element={<NotificationsPage />} />
          <Route path="/audit" element={<AuditPage />} />
          <Route path="/system" element={<SystemPage />} />
          <Route path="*" element={<div className="empty">Страница не найдена</div>} />
        </Routes>
      </main>
    </div>
  );
}
