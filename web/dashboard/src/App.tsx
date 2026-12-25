import { NavLink, Navigate, Route, Routes, useLocation } from "react-router-dom";
import { useAuth } from "./auth";
import { useLoad } from "./ui";
import { api } from "./api";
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

function Nav() {
  const { me, logout, can } = useAuth();
  const status = useLoad(() => api.get("/ai/status"), []);
  const unread = useLoad(() => api.get("/notifications?unread=true&limit=1"), []);
  const items: [string, string, boolean][] = [
    ["/", "Обзор", true],
    ["/projects", "Проекты", true],
    ["/tasks", "Задачи", true],
    ["/requests", "Обращения", can("can_view_tasks")],
    ["/specifications", "ТЗ", can("can_view_tasks")],
    ["/customer-approvals", "Согласования ТЗ", can("can_view_tasks")],
    ["/customers", "Заказчики", can("can_view_project")],
    ["/investigations", "Расследования", can("can_view_investigation")],
    ["/connections", "Интеграции", can("can_manage_integrations")],
    ["/knowledge", "База знаний", can("can_view_project")],
    ["/repositories", "Репозитории", can("can_view_repository")],
    ["/changes", "Изменения", can("can_view_tasks")],
    ["/approvals", "Технические approvals", can("can_approve_changes") || can("can_request_code_changes")],
    ["/devops", "DevOps", can("can_manage_servers") || can("can_execute_devops")],
    ["/ai", "AI и бюджет", can("can_view_ai_usage")],
    ["/users", "Пользователи", can("can_manage_users")],
    ["/audit", "Аудит", !!me?.is_owner || can("can_manage_users")],
    ["/system", "Система", true],
  ];
  return (
    <aside className="sidebar">
      <div className="brand">
        Personal AI Dev Manager
        <small>{me?.user.display_name} · {me?.user.role}</small>
      </div>
      <nav className="nav">
        {items.filter((i) => i[2]).map(([to, label]) => (
          <NavLink key={to} to={to} end={to === "/"}>
            {label}
          </NavLink>
        ))}
        <NavLink to="/notifications">Уведомления {unread.data?.unread ? `(${unread.data.unread})` : ""}</NavLink>
      </nav>
      <div className="sidebar-foot">
        AI: <span title={status.data?.reason}>{status.data?.mode ?? "…"}</span>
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
