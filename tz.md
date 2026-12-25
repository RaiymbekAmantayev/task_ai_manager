# MASTER TECHNICAL SPECIFICATION
# Personal AI Development Manager
## Version 5.0

**Project type:** Personal AI Development Management Platform  
**Architecture:** Modular Monolith  
**Backend:** Go  
**Database:** PostgreSQL  
**Frontend:** React + TypeScript + Vite  
**Communication:** Telegram Bot + Web Dashboard  
**AI Provider:** Provider-independent architecture  
**Initial AI budget:** $50/month  
**Initial AI models:** Sonnet 5, Opus 4.8  
**Initial AI dependency:** Optional  
**Deployment:** Personal VPS / Docker Compose

---

# 1. PROJECT VISION

## 1.1. Purpose

Создать персональную платформу управления разработкой, которая объединяет:

- Personal Development Manager.
- Project Intelligence.
- Task Manager.
- Customer Requirements Management.
- Technical Specification Manager.
- Customer Approval Workflow.
- Incident Investigation.
- External System Integrations.
- Change Manager.
- Approval Manager.
- Knowledge Base.
- DevOps Diagnostics.
- Optional AI Development Assistant.
- AI Cost Management.

Система должна помогать управлять процессом разработки от первоначального запроса заказчика до утверждённого ТЗ, реализации, проверки и регистрации результата.

## 1.2. Главная цель

**CUSTOMER-APPROVED SPECIFICATION FIRST**

Основная цель обработки новой функции или бага — получить техническое задание, которое изучил и явно утвердил заказчик.

Система не должна считать первоначальное сообщение заказчика достаточным техническим заданием.

Основной процесс:

```text
Customer Request
      |
      v
Requirement Analysis
      |
      v
Project Investigation
      |
      v
Clarification
      |
      v
Technical Specification
      |
      v
Internal Review
      |
      v
Customer Approval
      |
      v
Approved Specification
      |
      v
Development
      |
      v
Testing
      |
      v
Delivery
```

Реализация новой функциональности или обычного исправления бага не должна начинаться до утверждения соответствующей версии ТЗ заказчиком, за исключением отдельно разрешённой аварийной процедуры.

## 1.3. AI Independence

AI — дополнительный интеллектуальный слой, а не обязательная зависимость всей платформы.

Вся базовая система должна работать без Claude API или другого внешнего AI API.

Обычный Claude / Claude Code используется для разработки самой платформы.

Приложение не должно использовать пользовательскую подписку Claude как API.

---

# 2. PROJECT SCOPE

## 2.1. Supported projects

Каждый проект подключается вручную и явно.

Примеры:

- Telegram Attendance Bot.
- CRM Integrations.
- Teacher / Student Grading Application.
- Другие явно подключённые проекты.

## 2.2. Excluded projects

Не подключать автоматически:

- Talimger.
- Bilim Shynyna.
- Globalink.
- Корпоративные серверы и репозитории.
- Любые другие проекты без разрешения OWNER.

## 2.3. Project isolation

Каждый проект имеет независимые:

- Repository connections.
- Documentation.
- Knowledge Base.
- Tasks.
- Specifications.
- Investigations.
- Conversations.
- Changes.
- Permissions.
- AI budgets and usage reports.

Cross-project analysis разрешён только по явному запросу и при наличии соответствующих разрешений.

---

# 3. DEVELOPMENT WITHOUT AI API

На этапе разработки платформы Claude Code используется как внешний помощник.

Внутреннее приложение должно запускаться без AI API Key.

Без AI должны работать:

- Authentication.
- User Management.
- RBAC.
- Project Management.
- Task Manager.
- Kanban.
- Customer Approval.
- Specification Manager.
- Incident Investigation.
- External API Connectors.
- Event Timeline.
- Evidence Storage.
- Change Manager.
- Approval Manager.
- Telegram Bot.
- Dashboard.
- Notifications.
- Audit Logs.
- DevOps Diagnostics.
- System Health.

## 3.1. MockAIProvider

Реализовать MockAIProvider для тестирования.

Он должен:

- Не отправлять внешние запросы.
- Возвращать заранее подготовленные ответы.
- Имитировать успешные и неуспешные AI-операции.
- Тестировать очередь.
- Тестировать Fallback Mode.
- Тестировать обработку результатов.

Mock-ответы всегда должны маркироваться как тестовые.

---

# 4. TECHNOLOGY STACK

## Backend

- Go 1.22+ или актуальная стабильная поддерживаемая версия.
- Chi Router.
- PostgreSQL.
- pgx.
- SQL-first approach.
- Database migrations.
- Structured logging.
- REST API.
- Background workers.

## Frontend

- React.
- TypeScript.
- Vite.
- Responsive Dashboard.

## Telegram

- Telegram Bot API.
- Long Polling для MVP.
- Inline keyboards.
- Callback queries.

## Infrastructure

- Ubuntu 24.04 или актуальная поддерживаемая версия.
- Docker.
- Docker Compose.
- Nginx.
- PostgreSQL.
- HTTPS.

Не использовать микросервисы, Kafka, Kubernetes и Redis без доказанной необходимости.

---

# 5. SYSTEM ARCHITECTURE

Использовать Modular Monolith.

Предлагаемая структура:

```text
personal-ai-manager/
├── cmd/
│   └── server/
├── internal/
│   ├── auth/
│   ├── users/
│   ├── permissions/
│   ├── projects/
│   ├── repositories/
│   ├── knowledge/
│   ├── tasks/
│   ├── requirements/
│   ├── specifications/
│   ├── customerapproval/
│   ├── investigations/
│   ├── connectors/
│   │   ├── amocrm/
│   │   └── hh/
│   ├── timeline/
│   ├── evidence/
│   ├── changes/
│   ├── approvals/
│   ├── executor/
│   ├── telegram/
│   ├── notifications/
│   ├── audit/
│   ├── devops/
│   ├── ai/
│   │   ├── provider/
│   │   ├── router/
│   │   ├── budget/
│   │   ├── usage/
│   │   └── queue/
│   ├── config/
│   └── database/
├── migrations/
├── web/
│   └── dashboard/
├── docs/
├── tests/
├── deployments/
├── docker-compose.yml
└── README.md
```

Модули должны иметь чёткие границы ответственности.

Бизнес-логика не должна напрямую зависеть от Telegram или конкретного AI Provider.

---

# 6. USER MANAGEMENT & ACCESS CONTROL

## 6.1. Invitation-only access

Доступ только для предварительно авторизованных пользователей.

## 6.2. Roles

**OWNER**
- Полный контроль.
- Управление пользователями.
- Управление проектами.
- Управление permissions.
- Управление AI budget.
- Управление внешними интеграциями.
- Approval.
- Изменение Execution Policy.

**ADMIN**
- Административные действия в пределах назначенных разрешений.
- Не получает автоматически unrestricted server access.

**DEVELOPER**
- Работа с назначенными проектами.
- Просмотр разрешённого кода.
- Работа с задачами.
- Подготовка изменений при наличии разрешений.

**REPORTER**
- Создание BUG, FEATURE, GENERAL TASK.
- Просмотр собственных задач.
- Ответы на уточнения.

**VIEWER**
- Только чтение разрешённых данных.

## 6.3. Granular permissions

```text
can_view_project
can_view_tasks
can_create_tasks
can_edit_tasks
can_assign_tasks
can_delete_tasks

can_use_ai
can_generate_specs
can_view_ai_usage

can_view_repository
can_view_code
can_request_code_changes
can_prepare_changes

can_create_investigation
can_view_investigation
can_manage_integrations

can_submit_customer_approval
can_approve_customer_specification
can_approve_changes
can_execute_changes

can_manage_users
can_manage_projects
can_manage_ai_budget
can_manage_servers
can_execute_devops
```

Роли и granular permissions независимы.

Права проверяются на Backend для каждого endpoint, Telegram callback и внутренней операции.

Telegram ID является immutable внешним идентификатором.

При деактивации пользователя доступ отзывается немедленно.

Все попытки несанкционированного доступа логируются.

---

# 7. PROJECT MANAGEMENT

Функциональность:

- Создание проекта.
- Редактирование.
- Архивация.
- Подключение репозитория.
- Назначение участников.
- Настройка project permissions.
- Настройка Execution Policy.
- Просмотр задач.
- Просмотр ТЗ.
- Просмотр расследований.
- Просмотр Change History.

Для каждого проекта хранить:

- Project ID.
- Name.
- Description.
- Repository.
- Default branch.
- Tech stack.
- Environment.
- Status.
- Members.
- Settings.
- Created at.
- Updated at.

Подключение репозитория выполняется вручную.

---

# 8. PROJECT INTELLIGENCE

Модуль изучения существующего проекта.

Repository Scanner должен обнаруживать:

- Directory structure.
- Programming languages.
- Frameworks.
- Dependencies.
- Configuration files.
- API routes.
- Database migrations.
- Database schemas.
- Models.
- Services.
- Controllers.
- Jobs.
- Integrations.
- Documentation.
- Tests.

Поддержать incremental scanning по Git changes.

Хранить:

- Repository ID.
- Commit SHA.
- Scan timestamp.
- Scan status.
- Discovered files.
- Code symbols.
- References.
- Errors.

Запрещено передавать в AI:

- `.env`.
- Passwords.
- API keys.
- Private keys.
- Tokens.
- Credentials.

Без AI API сканер всё равно должен собирать структурированную информацию.

---

# 9. PROJECT KNOWLEDGE BASE

Для каждого проекта создать независимую базу знаний.

Типы:

- Architecture.
- Business Rules.
- Database.
- API.
- Integrations.
- Deployment.
- Technical Decisions.
- Known Issues.
- Technical Debt.
- Specifications.
- Incident History.
- Change History.

Каждая запись содержит:

- Project ID.
- Knowledge type.
- Content.
- Source reference.
- Source version.
- Confidence.
- Verification status.
- Created at.
- Updated at.

Для MVP использовать PostgreSQL Full Text Search.

pgvector — только при необходимости на более позднем этапе.

---

# 10. TASK MANAGER

## 10.1. Task types

```text
BUG
FEATURE
IMPROVEMENT
TECHNICAL_DEBT
REFACTOR
DEVOPS
INVESTIGATION
DOCUMENTATION
MAINTENANCE
```

## 10.2. Task statuses

```text
PENDING
BACKLOG
READY
IN_PROGRESS
WAITING_FOR_USER
AI_REVIEW
HUMAN_REVIEW
BLOCKED
DONE
CANCELLED
```

## 10.3. Task fields

- Task ID.
- Project ID.
- Title.
- Description.
- Type.
- Priority.
- Status.
- Creator.
- Assignee.
- Execution mode.
- Parent task.
- Specification ID.
- Investigation ID.
- Checklist.
- Dependencies.
- Comments.
- Attachments.
- Git branch.
- Commit SHA.
- Pull Request.
- Created at.
- Updated at.

## 10.4. Task History

Фиксировать:

- Status changes.
- Description changes.
- Assignment changes.
- Comments.
- Priority changes.
- Specification changes.
- Customer approval events.
- Investigation events.
- Important system events.

Использовать idempotency keys для создания задач.

---

# 11. CUSTOMER REQUIREMENTS MANAGEMENT

Этот модуль принимает исходные запросы заказчиков и преобразует их в структурированные требования.

## 11.1. Request types

- BUG.
- FEATURE.
- IMPROVEMENT.
- GENERAL REQUEST.

## 11.2. Request information

- Request ID.
- Customer ID.
- Project ID.
- Title.
- Description.
- Expected result.
- Actual result.
- Business priority.
- Attachments.
- Related objects.
- Created by.
- Created at.

Неизвестные поля необязательны.

## 11.3. Requirement analysis

При получении запроса система должна:

1. Определить проект.
2. Проверить доступ.
3. Изучить существующие требования.
4. Проверить текущую функциональность.
5. Изучить связанный код и БД при наличии доступа.
6. Выявить возможные конфликты.
7. Найти повторяющиеся требования.
8. Выявить недостающую информацию.
9. Запросить уточнения.

Не придумывать бизнес-логику при недостатке информации.

---

# 12. TECHNICAL SPECIFICATION MANAGER

Главная цель модуля — подготовка полноценного ТЗ для утверждения заказчиком.

## 12.1. Specification workflow

```text
REQUEST
   |
   v
PROJECT ANALYSIS
   |
   v
REQUIREMENT CLARIFICATION
   |
   v
SPECIFICATION DRAFT
   |
   v
INTERNAL REVIEW
   |
   v
CUSTOMER REVIEW
   |
   +------> CHANGES REQUESTED
   |                 |
   |                 v
   |           NEW VERSION
   |                 |
   +<----------------+
   |
   v
CUSTOMER APPROVED
   |
   v
READY FOR DEVELOPMENT
```

## 12.2. Specification structure

Каждое ТЗ должно содержать:

1. Title.
2. Goal.
3. Business Problem.
4. Current State.
5. Existing Functionality.
6. Source References.
7. Expected Behavior.
8. User Stories.
9. Functional Requirements.
10. Non-functional Requirements.
11. Business Rules.
12. Permissions.
13. Database Changes.
14. API Changes.
15. Architecture Changes.
16. Integrations.
17. Error Handling.
18. Security.
19. Edge Cases.
20. Backward Compatibility.
21. Tests.
22. Acceptance Criteria.
23. Scope.
24. Out of Scope.
25. Implementation Plan.
26. Risks.
27. Rollback Plan.
28. Open Questions.

Для BUG дополнительно:

- Reproduction Steps.
- Actual Behavior.
- Expected Behavior.
- Conditions.
- Affected Users.
- Frequency.
- Root Cause, если подтверждена.

## 12.3. Clarification policy

Если требования неполные:

- Не додумывать бизнес-правила.
- Формировать конкретные вопросы.
- Сохранять ответы.
- Обновлять требования.
- Сохранять историю уточнений.

Существенные предположения должны быть подтверждены заказчиком.

---

# 13. CUSTOMER APPROVAL MANAGER

Customer Approval — отдельный процесс, не смешивать с внутренним техническим Approval.

## 13.1. Specification statuses

```text
DRAFT
ANALYSIS
CLARIFICATION
INTERNAL_REVIEW
PENDING_CUSTOMER_APPROVAL
CHANGES_REQUESTED
APPROVED
REJECTED
SUPERSEDED
```

## 13.2. Approval workflow

1. Подготовить версию ТЗ.
2. Провести внутреннюю проверку.
3. Определить заказчика или уполномоченного представителя.
4. Отправить ТЗ на согласование.
5. Заказчик просматривает документ.
6. Заказчик утверждает или запрашивает изменения.
7. Система сохраняет результат.
8. При замечаниях создаётся новая версия.
9. После утверждения создаётся основание для разработки.

## 13.3. Approval evidence

Хранить:

- Specification ID.
- Version ID.
- Customer ID.
- Approver ID.
- Approval status.
- Approval timestamp.
- Approved document hash.
- Comments.
- Customer remarks.
- Approval channel.
- Audit reference.

Утверждённая версия не должна изменяться.

Изменение требований после утверждения требует новой версии и повторного согласования.

## 13.4. Important rule

OWNER не может автоматически подменять заказчика.

Внутреннее подтверждение технической корректности и внешнее согласование требований — разные действия.

## 13.5. Emergency exception

Аварийное исправление может выполняться по отдельной утверждённой политике.

После аварийного вмешательства необходимо:

- Зарегистрировать incident.
- Документировать выполненное изменение.
- Подготовить соответствующее ТЗ или post-incident specification.
- Получить требуемое согласование.

---

# 14. INCIDENT INVESTIGATION & CASE ANALYSIS

Отдельный модуль расследования проблемных случаев.

Цель — понять, что произошло, когда, почему и на каком этапе возникла проблема.

## 14.1. Supported systems

- amoCRM.
- HH.ru / HeadHunter.
- Другие внешние системы в будущем.

## 14.2. Investigation types

```text
INCIDENT
BUG_INVESTIGATION
INTEGRATION_FAILURE
DATA_MISMATCH
WORKFLOW_FAILURE
USER_ACTION_REVIEW
API_FAILURE
HISTORICAL_CASE
```

## 14.3. Investigation request

Поля:

- Investigation ID.
- Project ID.
- External System.
- Investigation Type.
- Object Type.
- Object ID.
- Problem Description.
- Time From.
- Time To.
- Timezone.
- Related Object IDs.
- User ID / Responsible User.
- Request ID.
- Correlation ID.
- Expected Behavior.
- Actual Behavior.
- Attachments.

Неизвестные поля необязательны.

## 14.4. amoCRM Connector

Использовать официальный API amoCRM.

В зависимости от доступных permissions и API возможностей получать:

- Deals.
- Contacts.
- Companies.
- Leads.
- Pipelines.
- Statuses.
- Responsible Users.
- Custom Fields.
- Notes.
- Available Event History.
- Related Entities.
- Available Webhook Information.

Не предполагать, что API предоставляет полную историю всех событий.

## 14.5. HH.ru Connector

Использовать официальный API HeadHunter.

В зависимости от доступных permissions получать:

- Vacancies.
- Resumes.
- Applicants.
- Negotiations.
- Applications.
- Status Information.
- Available History.
- Employer Information.
- API Response Metadata.

Фактический перечень данных определяется возможностями API и правами авторизации.

## 14.6. Connector architecture

Создать независимые адаптеры:

- AmoCRMConnector.
- HHConnector.
- MockConnector.

Пример интерфейса:

```go
type ExternalSystemConnector interface {
    GetObject(ctx context.Context, req ObjectRequest) (*ExternalObject, error)

    GetHistory(ctx context.Context, req HistoryRequest) (*EventHistory, error)

    GetRelatedObjects(ctx context.Context, req RelatedObjectsRequest) ([]ExternalObject, error)

    HealthCheck(ctx context.Context) error
}
```

Конкретные реализации должны соответствовать API каждого провайдера.

## 14.7. Data collection

После запуска расследования:

1. Проверить permissions.
2. Проверить подключение.
3. Проверить Object ID.
4. Проверить временной интервал.
5. Выполнить API requests.
6. Получить доступную историю.
7. Получить связанные события.
8. Сохранить данные.
9. Зафиксировать недостающую информацию.
10. Зарегистрировать ошибки.

Все операции расследования по умолчанию read-only.

Поддержать pagination, rate limits и controlled retries.

## 14.8. Event Timeline

Ключевая функция.

Для каждого события хранить:

- Event ID.
- Investigation ID.
- External System.
- Source Event ID.
- Event Type.
- Object Type.
- Object ID.
- Actor.
- Event Timestamp.
- Received Timestamp.
- Processing Timestamp.
- Request ID.
- Correlation ID.
- Source Reference.
- Evidence Reference.
- Normalized Event Data.

Различать:

- Время фактического события.
- Время отправки.
- Время получения.
- Время обработки.

Все timestamps хранить в UTC и отображать в timezone пользователя.

Не выдавать время получения webhook за время изменения объекта.

## 14.9. Event Correlation

Сопоставлять события между внешними системами и собственным Backend по:

- Request ID.
- Correlation ID.
- External Object ID.
- Internal Object ID.
- Webhook ID.
- Event ID.
- Timestamps.

Совпадение только по времени является гипотезой, а не доказанным совпадением.

## 14.10. Backend Log Analysis

Если подключены разрешённые репозитории и логи, анализировать:

- Application logs.
- Error logs.
- Request logs.
- Webhook logs.
- Database operation logs.
- Integration logs.
- HTTP status codes.
- Sanitized response bodies.
- Stack traces.
- Retry history.

Сопоставлять внешние события с внутренними логами.

Если данных нет, явно сообщать об этом.

## 14.11. Root Cause Analysis

Расследование должно отвечать:

- Что произошло?
- Когда?
- Какое действие запустило процесс?
- Какая система была источником?
- Как передавались события?
- На каком этапе возникла ошибка?
- Какие операции выполнились?
- Какие не выполнились?
- Какие данные изменились?
- Что не изменилось?
- Какова первопричина?
- Какие последствия возникли?

Разделять результаты:

```text
FACT
HYPOTHESIS
UNKNOWN
```

Нельзя представлять гипотезу как доказанную первопричину.

## 14.12. Investigation Report

Отчёт должен содержать:

1. Investigation Summary.
2. Report ID.
3. External System.
4. Investigated Objects.
5. Problem Description.
6. Investigation Period.
7. Data Sources.
8. Collection Results.
9. Event Timeline.
10. Confirmed Facts.
11. Detected Errors.
12. Root Cause.
13. Hypotheses.
14. Business Impact.
15. Technical Impact.
16. Missing Evidence.
17. Recommendations.
18. Proposed Fix.
19. Related Tasks.
20. Evidence References.

Отчёт доступен в Dashboard и должен поддерживать экспорт.

## 14.13. Investigation statuses

```text
CREATED
WAITING_FOR_ACCESS
COLLECTING_DATA
DATA_COLLECTION_COMPLETED
ANALYZING
WAITING_FOR_ADDITIONAL_DATA
REPORT_READY
ROOT_CAUSE_CONFIRMED
ROOT_CAUSE_NOT_CONFIRMED
CLOSED
FAILED
```

## 14.14. Connection with Task Manager

Если обнаружена необходимость исправления:

- Создать BUG или IMPROVEMENT.
- Привязать Investigation ID.
- Сохранить доказательства.
- Сохранить подтверждённую Root Cause.
- Добавить рекомендации.
- Не создавать дубликаты.

Если нужна новая функциональность — создать FEATURE.

Затем запустить Customer-Approved Specification Workflow.

## 14.15. AI independence

Без AI должны работать:

- API requests.
- Data collection.
- Pagination.
- Event normalization.
- Timestamp conversion.
- Sorting.
- Filtering.
- Exact ID correlation.
- Evidence storage.
- Timeline.
- Structured report.

AI может использоваться для сложной интерпретации и объяснения причин.

---

# 15. EXECUTION POLICY

Для каждого проекта и действия задавать:

```text
SELF_SERVICE
AI_PREPARE
AI_EXECUTE
BLOCKED
```

**SELF_SERVICE:** инструкции пользователю без выполнения изменений.

**AI_PREPARE:** подготовка кода, SQL, конфигурации и PR без выполнения.

**AI_EXECUTE:** разрешённое выполнение после approval.

**BLOCKED:** операция запрещена.

По умолчанию:

```text
default_execution_policy = SELF_SERVICE
```

AI не должен выполнять изменения только потому, что считает их безопасными.

---

# 16. APPROVAL MANAGER

Для чувствительных технических действий:

1. Prepare action.
2. Risk classification.
3. Immutable payload.
4. Payload hash.
5. Human-readable summary.
6. Authorized approver.
7. Approve / Reject.
8. Revalidate permissions.
9. Revalidate payload.
10. Execute.
11. Record result.

Approval:

- Одноразовый.
- Срок действия ограничен.
- Привязан к payload.
- Аннулируется при изменении payload.
- Защищён от повторного выполнения.

Для высокорисковых действий предусмотреть независимого approver.

Этот модуль не заменяет Customer Approval Manager.

---

# 17. CHANGE MANAGER

Каждое изменение должно иметь:

- Change ID.
- Task ID.
- Project ID.
- Author.
- Change Type.
- Description.
- Reason.
- Affected Files.
- Before References.
- After References.
- Diff.
- Commit SHA.
- Approval ID.
- Verification Results.
- Risk Level.
- Timestamp.
- Status.

Типы:

```text
CODE_CHANGE
DATABASE_CHANGE
API_CHANGE
CONFIGURATION_CHANGE
DEVOPS_CHANGE
DOCUMENTATION_CHANGE
REFACTOR
```

Статусы:

```text
PROPOSED
WAITING_APPROVAL
APPROVED
EXECUTING
COMPLETED
FAILED
PARTIALLY_COMPLETED
REVERTED
REJECTED
```

Нельзя выполнять AI-изменения без Task ID и Change ID.

---

# 18. RESTRICTED EXECUTOR

Запрещено предоставлять AI произвольный Shell.

Требования:

- Command allowlist.
- Least privilege.
- No unrestricted root.
- No arbitrary SSH.
- No arbitrary shell.
- No access to secrets.
- No `.env` reading.
- No firewall changes.
- No unrestricted database operations.
- No destructive migrations without separate approval.
- No corporate infrastructure access.

---

# 19. DEVOPS DIAGNOSTICS

Модуль диагностики личного VPS:

- CPU.
- RAM.
- Disk.
- Docker.
- Application health.
- PostgreSQL health.
- Nginx.
- Application logs.
- Container logs.
- Disk space warnings.

На MVP — преимущественно диагностика и инструкции.

Автоматические действия добавлять позднее через Restricted Executor и Approval Manager.

---

# 20. OPTIONAL AI INTEGRATION

AI не обязателен для запуска системы.

## 20.1. Provider abstraction

Реализовать независимый интерфейс:

```go
type AIProvider interface {
    AnalyzeTask(ctx context.Context, task Task) (*Analysis, error)

    GenerateSpec(ctx context.Context, req SpecRequest) (*Specification, error)

    ReviewCode(ctx context.Context, req CodeReviewRequest) (*CodeReview, error)

    InvestigateCase(ctx context.Context, req InvestigationRequest) (*InvestigationAnalysis, error)
}
```

Конкретный контракт уточнить при архитектурном проектировании.

## 20.2. Providers

Начальная структура:

```text
AIProvider
    |
    +-- MockAIProvider
    |
    +-- AnthropicProvider
```

В будущем можно добавить других провайдеров без изменения основной бизнес-логики.

## 20.3. Configuration

```env
AI_ENABLED=true
AI_PROVIDER=anthropic
AI_MONTHLY_BUDGET_USD=50
AI_DAILY_BUDGET_USD=
AI_DEFAULT_MODEL=sonnet-5
AI_COMPLEX_MODEL=opus-4.8
```

Если AI отключён или API недоступен, основные процессы продолжают работать.

---

# 21. AI MODEL ROUTER

Один из наиболее важных модулей для контроля расходов.

Система не должна отправлять все запросы в самую дорогую модель.

Model Router выбирает модель на основании:

- Operation Type.
- Task Complexity.
- Required Accuracy.
- Context Size.
- Expected Output Size.
- Current Budget.
- User Permissions.
- Model Availability.

## 21.1. Initial model pricing

Использовать следующие исходные тарифы, предоставленные для планирования:

| Model | Input / 1M tokens | Output / 1M tokens |
|---|---:|---:|
| Sonnet 5 | $3 | $15 |
| Opus 4.8 | $15 | $75 |

Цены хранить в конфигурации или таблице model_pricing.

Не зашивать тарифы непосредственно в бизнес-логику.

Перед обновлением цен OWNER может изменить их через Dashboard.

Если провайдер меняет тарифы, система должна использовать актуальную конфигурацию.

## 21.2. Operation routing

Начальная маршрутизация:

| Operation | Default model | Reason |
|---|---|---|
| Task classification | Sonnet 5 | Простая обработка |
| Requirement extraction | Sonnet 5 | Структурирование |
| Clarification generation | Sonnet 5 | Подготовка вопросов |
| Specification draft | Sonnet 5 | Основная работа |
| Specification review | Sonnet 5 | Проверка |
| Codebase analysis | Sonnet 5 | Базовый анализ |
| Incident timeline explanation | Sonnet 5 | Интерпретация фактов |
| Root cause investigation | Sonnet 5 → Opus 4.8 | Сложность зависит от случая |
| Complex architecture analysis | Opus 4.8 | Сложные решения |
| Large integration investigation | Sonnet 5 → Opus 4.8 | Эскалация при необходимости |
| Final complex technical review | Opus 4.8 | Независимая глубокая проверка |

Opus не должен вызываться автоматически для каждой задачи.

## 21.3. Escalation policy

Последовательность:

1. Сначала определить сложность задачи.
2. Использовать Sonnet для стандартных операций.
3. Проверить качество и полноту результата.
4. Если задача не решена, определить причину.
5. При необходимости подготовить компактный контекст.
6. Передать сложную задачу Opus.
7. Сохранить результаты обеих операций.
8. Зафиксировать стоимость.

Не отправлять Opus весь контекст повторно без необходимости.

Пользователь должен видеть причину использования более дорогой модели.

## 21.4. Fallback

Если Opus недоступен или бюджет недостаточен:

- Попробовать Sonnet, если он способен выполнить операцию.
- Не понижать качество скрытно.
- Обозначить ограничения результата.
- Запросить ручную проверку, если уверенности недостаточно.

Если AI недоступен полностью — Fallback Mode.

---

# 22. AI BUDGET MANAGEMENT

## 22.1. Monthly budget

Начальный лимит:

**$50 за календарный месяц.**

Это денежный лимит, а не фиксированное количество токенов.

Правила:

- Сброс 1-го числа каждого месяца.
- Входящие токены учитываются по входному тарифу.
- Исходящие токены учитываются по выходному тарифу.
- Стоимость рассчитывается по фактически использованной модели.
- Все AI-запросы учитываются.
- При достижении лимита необязательные AI-запросы блокируются.
- Core Platform продолжает работать.

Не считать входящие и исходящие токены по одинаковой цене.

## 22.2. Budget allocation

Начальное распределение:

| Категория | Месячный бюджет | Доля |
|---|---:|---:|
| Standard AI — Sonnet | $35 | 70% |
| Complex AI — Opus | $10 | 20% |
| Reserve | $5 | 10% |
| **Total** | **$50** | **100%** |

Это внутренние плановые лимиты, а не обязательное расходование денег.

Неиспользованный бюджет не должен автоматически тратиться.

## 22.3. Allocation behavior

- Sonnet имеет отдельный soft budget.
- Opus имеет отдельный soft budget.
- Reserve предназначен для важных задач и непредвиденных расходов.
- OWNER может изменить распределение.
- Система не должна расходовать резерв на обычные задачи без необходимости.
- Неиспользованный бюджет одной категории может быть перераспределён только по установленной политике или решению OWNER.
- Общий месячный лимит $50 нельзя превышать без явного разрешения OWNER.

## 22.4. Budget levels

Предусмотреть уведомления:

| Использование общего бюджета | Действие |
|---|---|
| 50% — $25 | Информационное уведомление |
| 70% — $35 | Предупреждение о расходах |
| 80% — $40 | Ограничение необязательных Opus-запросов |
| 90% — $45 | Сохранение резерва для приоритетных задач |
| 100% — $50 | Блокировка новых платных AI-запросов |

При достижении 100%:

- Не отправлять новые платные запросы.
- Не выполнять бесконечные retries.
- Не блокировать Task Manager.
- Не блокировать Customer Approval.
- Не блокировать Investigation Data Collection.
- Не блокировать Dashboard.
- Переключить AI-dependent operations в Fallback Mode.

Уже выполняющийся запрос должен корректно завершиться или обработать ошибку в соответствии с лимитами провайдера.

## 22.5. Priority levels

При ограниченном бюджете операции имеют приоритет:

**P1 — Critical**
- Критические расследования.
- Подготовка обязательного ТЗ.
- Исправление ошибок, блокирующих бизнес-процесс.

**P2 — Normal**
- Обычный анализ задач.
- Подготовка новых функций.
- Анализ интеграций.

**P3 — Optional**
- Повторный анализ без новых данных.
- Общие консультации.
- Экспериментальные запросы.
- Необязательные Code Reviews.

При нехватке бюджета P3 блокируется первой.

P1 не получает права превысить общий месячный лимит.

## 22.6. Per-user limits

OWNER может устанавливать лимиты:

- Общий лимит пользователя.
- Лимит на модель.
- Лимит на тип операции.
- Дневной лимит.
- Месячный лимит.

Ни один пользователь не должен иметь возможность обходить общий бюджет через создание нескольких запросов или параллельных задач.

## 22.7. Per-project limits

Для каждого проекта предусмотреть:

- Monthly budget allocation.
- Actual cost.
- Input tokens.
- Output tokens.
- Number of requests.
- Cost by model.
- Cost by operation.

Проектные лимиты не должны позволять превысить глобальный лимит.

## 22.8. Token and cost calculation

Для каждого AI-запроса хранить:

- Provider.
- Model.
- Operation Type.
- Project ID.
- User ID.
- Task ID.
- Investigation ID.
- Input Tokens.
- Output Tokens.
- Cached Input Tokens, если применимо.
- Actual Cost.
- Currency.
- Request ID.
- Provider Response ID.
- Execution Duration.
- Status.
- Created At.

Формула для базового тарифа:

```text
input_cost =
    input_tokens / 1_000_000 * input_price

output_cost =
    output_tokens / 1_000_000 * output_price

total_cost =
    input_cost + output_cost
```

Если провайдер предоставляет дополнительные категории тарификации, например cache write или cache read, учитывать их отдельно.

Использовать фактические данные usage от провайдера, когда они доступны.

Предварительный расчёт до запроса не должен считаться окончательной стоимостью.

## 22.9. Cost estimation before execution

Перед отправкой запроса система должна:

1. Оценить размер контекста.
2. Определить модель.
3. Оценить input tokens.
4. Установить output token limit.
5. Рассчитать ориентировочную стоимость.
6. Проверить остаток бюджета.
7. Разрешить или отклонить запрос.

Если ожидаемая стоимость превышает доступный лимит, запрос не отправляется без разрешённого исключения.

## 22.10. Dashboard

Раздел AI Usage должен показывать:

- Monthly Budget.
- Total Spent.
- Remaining Budget.
- Sonnet Spending.
- Opus Spending.
- Reserve.
- Input Tokens.
- Output Tokens.
- Requests Count.
- Cost by Project.
- Cost by User.
- Cost by Operation.
- Daily Spending Chart.
- Monthly Spending History.

## 22.11. Budget settings

OWNER должен иметь возможность:

- Изменить месячный лимит.
- Изменить распределение Sonnet / Opus.
- Изменить Reserve.
- Изменить per-user limits.
- Изменить per-project limits.
- Отключить Opus.
- Отключить AI полностью.
- Разрешить отдельный платный запрос сверх soft budget, если общий лимит ещё не исчерпан.

Повышение общего лимита выше $50 требует явного подтверждения OWNER.

## 22.12. Monthly reset

Сброс бюджета происходит первого числа календарного месяца в timezone Asia/Almaty.

История предыдущих месяцев сохраняется.

Нельзя удалять старые расходы при сбросе.

Сброс означает только открытие нового бюджетного периода.

---

# 23. AI COST OPTIMIZATION

Для сохранения бюджета использовать:

1. Sonnet как модель по умолчанию.
2. Opus только для сложных задач.
3. Не отправлять весь репозиторий в каждом запросе.
4. Использовать Project Knowledge retrieval.
5. Ограничивать контекст релевантными файлами.
6. Кешировать неизменяемые результаты.
7. Не повторять одинаковые запросы без новых данных.
8. Использовать deterministic Go logic для обычных операций.
9. Сокращать лишние системные инструкции.
10. Ограничивать output tokens.
11. Объединять небольшие совместимые запросы, если это не ухудшает качество.
12. Разделять большие расследования на этапы.
13. Сохранять промежуточные результаты.
14. Не передавать секреты.
15. Учитывать стоимость каждого повторного запроса.

## 23.1. Context Management

Не использовать полную историю проекта как постоянный контекст.

Собирать контекст под конкретную задачу:

```text
Task
  |
  +-- Relevant Requirements
  +-- Related Specifications
  +-- Relevant Files
  +-- Relevant Database Schema
  +-- Relevant API Documentation
  +-- Related Logs
  +-- Previous Findings
```

Каждый AI Run должен иметь ограниченный и проверяемый набор данных.

## 23.2. Caching

Кешировать:

- Повторные классификации.
- Неизменившиеся фрагменты документации.
- Project summaries.
- Результаты анализа неизменившихся файлов.
- Справочную информацию.

Не использовать устаревший кеш, если исходные данные изменились.

---

# 24. AI FAILURE & FALLBACK MODE

Основные режимы:

```text
AI_DISABLED
AI_AVAILABLE
AI_UNAVAILABLE
AI_BUDGET_EXCEEDED
FALLBACK_MODE
```

При недоступности провайдера:

- Circuit Breaker.
- Controlled retries.
- Exponential backoff.
- Error classification.
- Provider health monitoring.

При исчерпании бюджета не выполнять бесконечные retries.

Fallback Mode должен поддерживать:

- Создание задач.
- Просмотр задач.
- Создание BUG.
- Создание FEATURE.
- Customer Approval.
- Просмотр проектов.
- Получение уведомлений.
- Создание расследований.
- Сбор данных через внешние API.
- Построение временной шкалы.
- Сохранение доказательств.
- Ручное оформление отчётов.

При восстановлении AI задачи обрабатываются без дублирования.

AI не должен автоматически выполнять изменения кода после восстановления.

---

# 25. NOTIFICATION SYSTEM

Telegram notifications:

- New task.
- Task assigned.
- Task status changed.
- Clarification required.
- Specification ready.
- Customer approval required.
- Customer requested changes.
- Specification approved.
- Investigation completed.
- Root cause not confirmed.
- Approval required.
- Change completed.
- Change failed.
- AI provider unavailable.
- Budget warning.
- Budget exceeded.

Telegram должен показывать краткую информацию и ссылку на Dashboard.

Полные отчёты, Diff и расследования доступны в Dashboard.

---

# 26. WEB DASHBOARD

Основные разделы:

1. Overview.
2. Projects.
3. Customers.
4. Tasks / Kanban.
5. Requirements.
6. Specifications.
7. Customer Approvals.
8. Investigations.
9. Incident Timeline.
10. External Integrations.
11. Changes.
12. Technical Approvals.
13. Users.
14. Permissions.
15. Repositories.
16. Project Knowledge.
17. Notifications.
18. System Health.
19. AI Settings.
20. AI Usage.
21. Budget Management.
22. Audit Logs.

AI Settings и AI Usage должны отображать реальный статус интеграции.

---

# 27. DATABASE DESIGN

Использовать PostgreSQL.

## Users & Access

```text
users
user_permissions
project_members
project_permissions
user_invitations
user_sessions
access_audit_logs
```

## Projects

```text
projects
project_settings
servers
repositories
repository_scans
code_symbols
project_documents
project_knowledge
```

## Requirements & Customers

```text
customers
customer_contacts
customer_requests
requirements
requirement_clarifications
requirement_answers
```

## Specifications & Customer Approval

```text
feature_specs
spec_versions
specification_sections
clarification_requests
clarification_answers
customer_approvals
customer_approval_events
```

## Tasks

```text
tasks
task_comments
task_events
task_checklists
task_dependencies
task_attachments
```

## Investigations

```text
external_systems
external_connections
external_connection_permissions
investigations
investigation_objects
investigation_events
investigation_evidence
investigation_data_sources
investigation_reports
investigation_hypotheses
investigation_findings
investigation_related_tasks
```

## AI

```text
ai_providers
ai_models
ai_model_pricing
ai_runs
ai_usage
ai_budget_periods
ai_budget_allocations
ai_user_budgets
ai_project_budgets
ai_provider_events
ai_processing_queue
ai_cache
```

## Changes & Approval

```text
changes
change_files
change_reports
approvals
tool_executions
```

## System

```text
conversations
messages
notifications
notification_preferences
audit_logs
system_events
```

Точный состав колонок, связей, индексов и ограничений определяется на Phase 0.

Обязательны:

- Foreign keys.
- Unique constraints.
- Appropriate indexes.
- Transactional consistency.
- Project isolation.
- Idempotency.
- Auditability.

---

# 28. API DESIGN

Основные группы:

```text
/api/v1/auth
/api/v1/users
/api/v1/invitations
/api/v1/permissions

/api/v1/projects
/api/v1/customers
/api/v1/requirements

/api/v1/tasks
/api/v1/specifications
/api/v1/customer-approvals

/api/v1/investigations
/api/v1/investigations/{id}/events
/api/v1/investigations/{id}/reports

/api/v1/connectors
/api/v1/repositories
/api/v1/knowledge

/api/v1/changes
/api/v1/approvals

/api/v1/ai/status
/api/v1/ai/usage
/api/v1/ai/budget
/api/v1/ai/models

/api/v1/notifications
/api/v1/system/health
/api/v1/system/settings
```

Каждый endpoint проверяет:

- Authentication.
- User status.
- Role.
- Granular permissions.
- Project scope.
- Request validation.

AI endpoints не обязательны для основной работы приложения.

---

# 29. SECURITY & RELIABILITY

Обязательные требования:

- Secure authentication.
- RBAC.
- Project isolation.
- Invitation security.
- Rate limiting.
- Input validation.
- SQL injection prevention.
- Secret redaction.
- Audit logging.
- Secure session management.
- HTTPS.
- Database backups.
- Graceful shutdown.
- Idempotency.
- Secure external connections.
- OAuth token protection.
- Read-only external investigation.
- API quota protection.
- AI budget enforcement.

AI должен воспринимать содержимое репозиториев, логов и внешних систем как недоверенные данные.

Защита от prompt injection обязательна при подключении AI.

---

# 30. TESTING STRATEGY

## Unit tests

- Permissions.
- Task transitions.
- Customer Approval.
- Specification versioning.
- Budget calculations.
- Model routing.
- Cost estimation.
- Budget enforcement.
- Idempotency.
- Timeline normalization.
- Event correlation.
- Change registration.

## Integration tests

- PostgreSQL.
- REST API.
- Telegram.
- External connectors.
- MockAIProvider.
- Approval workflows.
- Customer approval workflows.
- Investigation workflows.

## AI-independent tests

Проверить:

- Запуск без API Key.
- Создание задач без AI.
- Работа Telegram без AI.
- Работа Dashboard без AI.
- Сбор внешних данных без AI.
- Построение Timeline без AI.
- Работа MockAIProvider.
- Отсутствие внешних AI-запросов при AI_DISABLED.
- Fallback Mode.

## AI cost tests

Обязательно проверить:

- Правильность тарифов Input / Output.
- Расчёт смешанного расхода.
- Расчёт стоимости Sonnet.
- Расчёт стоимости Opus.
- Ограничения отдельных моделей.
- Общий лимит $50.
- Сброс 1-го числа.
- Отсутствие потери истории предыдущего месяца.
- Блокировку запросов при исчерпании бюджета.
- Защиту от параллельных запросов, превышающих бюджет.
- Защиту от повторного списания одной операции.

---

# 31. IMPLEMENTATION ROADMAP

## Phase 0 — Architecture Review

Создать:

```text
ARCHITECTURE.md
DATABASE_DESIGN.md
SECURITY_DESIGN.md
API_SPECIFICATION.md
IMPLEMENTATION_PLAN.md
OPEN_QUESTIONS.md
RISK_REGISTER.md
```

Только анализ и проектирование. Без полноценной реализации.

## Phase 1 — Foundation

- Go initialization.
- PostgreSQL.
- Migrations.
- Configuration.
- Logging.
- REST API.
- Docker Compose.
- Health checks.

## Phase 2 — User Management & RBAC

- Users.
- Invitations.
- Authentication.
- Permissions.
- Project scopes.
- Audit logs.

## Phase 3 — Project Management

- Projects.
- Members.
- Settings.
- Repository registry.
- Project isolation.

## Phase 4 — Task Manager

- CRUD.
- Task types.
- Statuses.
- History.
- Comments.
- Assignments.
- Kanban API.

## Phase 5 — Telegram Bot & Fallback

- Telegram authentication.
- Commands.
- Bug creation.
- Feature creation.
- General tasks.
- Confirmation workflow.
- Notifications.
- Deduplication.

## Phase 6 — Customer Requirements & Specifications

- Customer management.
- Request management.
- Clarifications.
- Specification creation.
- Versioning.
- Internal review.

## Phase 7 — Customer Approval

- Customer review.
- Approval workflow.
- Change requests.
- Immutable versions.
- Approval evidence.
- READY FOR DEVELOPMENT.

## Phase 8 — Dashboard

- Projects.
- Tasks.
- Customers.
- Specifications.
- Customer approvals.
- Users.
- Permissions.
- Audit logs.

## Phase 9 — Incident Investigation

- Investigation CRUD.
- External system registry.
- MockConnector.
- Data Collection Engine.
- Timeline Builder.
- Evidence Storage.
- Report Generator.

## Phase 10 — External Connectors

- amoCRM.
- HH.ru.
- Authentication.
- API permissions.
- Pagination.
- Rate limits.
- Data normalization.
- Integration monitoring.

## Phase 11 — Change Manager & Technical Approval

- Change registration.
- Risk classification.
- Approval.
- Payload hashing.
- Execution reports.

## Phase 12 — Project Intelligence

- Repository scanning.
- Incremental scanning.
- Code symbols.
- Database discovery.
- API discovery.
- Secret exclusion.

## Phase 13 — Optional AI Integration

- AIProvider.
- MockAIProvider.
- AnthropicProvider.
- Model Router.
- Sonnet / Opus configuration.
- AI Task Analysis.
- Specification Generation.
- Incident Analysis.
- Code Review.
- AI Processing Queue.

## Phase 14 — AI Cost Management

- Model pricing.
- Usage tracking.
- $50 monthly budget.
- Budget allocation.
- Per-user limits.
- Per-project limits.
- Dashboard.
- Alerts.
- Fallback on budget exhaustion.

## Phase 15 — Restricted Executor & DevOps

- Command allowlist.
- Least privilege.
- VPS diagnostics.
- Approval integration.
- Execution audit.

## Phase 16 — Hardening

- Security review.
- Performance tests.
- Backup validation.
- Recovery tests.
- End-to-end tests.
- Production readiness.

---

# 32. MVP ACCEPTANCE CRITERIA

MVP должен удовлетворять следующим условиям:

1. Система запускается без AI API Key.
2. Работает User Management.
3. Работает RBAC.
4. Можно вручную подключать проекты.
5. Работает Task Manager.
6. Работает Telegram Bot.
7. Работает Dashboard.
8. Работает Customer Requirements Management.
9. Можно подготовить ТЗ.
10. Можно задавать уточняющие вопросы.
11. Можно отправить ТЗ заказчику.
12. Заказчик может утвердить конкретную версию.
13. Можно запросить изменения.
14. Старая утверждённая версия остаётся неизменной.
15. Только APPROVED ТЗ переводит обычную задачу в READY FOR DEVELOPMENT.
16. Можно создать расследование.
17. Работает MockConnector.
18. Система сохраняет полученные события.
19. Работает Timeline.
20. Работает Evidence Storage.
21. Можно сформировать Investigation Report.
22. Работает Change Manager.
23. Работает технический Approval Manager.
24. Все чувствительные операции проверяют permissions.
25. Fallback Mode сохраняет основные функции.
26. Нет автоматического доступа к корпоративной инфраструктуре.

После подключения AI дополнительно проверить:

27. AI работает через Provider abstraction.
28. Sonnet и Opus выбираются через Model Router.
29. Стоимость каждого запроса фиксируется.
30. Общий месячный бюджет $50 enforced на Backend.
31. Расходы разделяются по пользователям, проектам и операциям.
32. Система уведомляет о достижении бюджетных порогов.
33. При исчерпании бюджета AI отключается, но Core Platform продолжает работать.

---

# 33. CLAUDE CODE DEVELOPMENT INSTRUCTIONS

Claude Code является внешним инструментом разработки платформы, а не частью её runtime.

## Initial task

Выполнить только Architecture Review.

Не начинать полноценную реализацию.

Подготовить архитектурные документы из Phase 0.

## Mandatory rules

Перед реализацией каждой функции:

1. Изучить текущую архитектуру.
2. Проверить существующие модули.
3. Проверить БД.
4. Проверить API.
5. Найти повторно используемый код.
6. Определить затрагиваемые модули.
7. Оценить риски.
8. Подготовить план.
9. Запросить подтверждение для архитектурных или чувствительных изменений.

Не придумывать бизнес-логику.

При недостатке требований задавать вопросы.

## Change tracking

Каждое изменение должно быть связано с Task ID и зарегистрировано в Change Manager.

До реализации Change Manager использовать временный Markdown change log.

## Explanation requirements

Для небольших изменений:

- Что изменено.
- Какие файлы затронуты.
- Какие тесты выполнены.

Для больших изменений:

- Цель.
- Причина.
- Архитектура до и после.
- Затронутые модули.
- Изменения БД.
- Изменения API.
- Совместимость.
- Риски.
- Тесты.
- Непроверенные моменты.
- Rollback plan.

Не сообщать об успешном выполнении, если тесты не запускались или операция завершилась частично.

---

# 34. FINAL ARCHITECTURAL PRINCIPLES

Основные принципы платформы:

**1. Customer Approval First**

Главная цель обработки BUG и FEATURE — получить утверждённое заказчиком ТЗ.

**2. AI Is Optional**

Базовая платформа работает без AI API.

**3. Investigation Before Assumption**

Перед выводами необходимо собрать доступные доказательства и построить хронологию событий.

**4. Facts Before Hypotheses**

Факты, гипотезы и неизвестные данные должны быть разделены.

**5. Sonnet First, Opus When Necessary**

Не использовать дорогую модель там, где достаточно более дешёвой.

**6. $50 Monthly Hard Budget**

Общий месячный бюджет контролируется Backend и не превышается автоматически.

**7. Deterministic Operations First**

Обычные операции выполняются Go Backend без обращения к AI.

**8. No Unapproved Changes**

Нельзя выполнять обычные изменения без утверждённого ТЗ и необходимых технических разрешений.

**9. Full Auditability**

Все важные действия, согласования, расследования и изменения должны иметь историю.

**10. Replaceable AI Provider**

AI должен быть отключаемым и заменяемым без перестройки основной системы.

---

# FINAL SYSTEM WORKFLOW

```text
              CUSTOMER REQUEST
                     |
                     v
             REQUIREMENT ANALYSIS
                     |
                     v
              PROJECT INTELLIGENCE
                     |
                     v
           INCIDENT INVESTIGATION
              (if necessary)
                     |
                     v
                AI ANALYSIS
              (if enabled)
                     |
                     v
             TECHNICAL SPECIFICATION
                     |
                     v
                INTERNAL REVIEW
                     |
                     v
              CUSTOMER APPROVAL
                     |
                     v
              APPROVED SPECIFICATION
                     |
                     v
                 DEVELOPMENT
                     |
                     v
                CODE REVIEW
                     |
                     v
                  TESTING
                     |
                     v
              CHANGE REGISTRATION
                     |
                     v
                  DELIVERY
```

AI Cost Management контролирует все AI-вызовы независимо от того, в каком модуле они происходят.

**Итоговая концепция: платформа должна превращать запрос заказчика в проверенное, документированное и утверждённое ТЗ, помогать расследовать реальные технические проблемы, а затем контролировать разработку и изменения. AI ускоряет этот процесс, но не заменяет бизнес-логику, доказательства, решения заказчика и контроль доступа.**