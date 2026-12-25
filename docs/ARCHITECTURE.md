# ARCHITECTURE — Personal AI Development Manager

**Статус:** Phase 0 — Draft v0.1 (на согласование OWNER)
**Источник требований:** [`tz.md`](../tz.md) (Master Technical Specification v5.0)
**Связанные документы:** [DATABASE_DESIGN](DATABASE_DESIGN.md) · [SECURITY_DESIGN](SECURITY_DESIGN.md) · [API_SPECIFICATION](API_SPECIFICATION.md) · [IMPLEMENTATION_PLAN](IMPLEMENTATION_PLAN.md) · [OPEN_QUESTIONS](OPEN_QUESTIONS.md) · [RISK_REGISTER](RISK_REGISTER.md)

> Решения, помеченные **[OQ-n]**, зависят от ответа на открытый вопрос из `OPEN_QUESTIONS.md`. До ответа используется указанное значение по умолчанию.

---

## 1. Архитектурные драйверы

Требования ТЗ, которые сильнее всего влияют на архитектуру:

| # | Драйвер | Источник в ТЗ | Архитектурное следствие |
|---|---|---|---|
| D1 | Customer-Approved Specification First | §1.2, §12, §13 | Отдельный модуль `customerapproval`; неизменяемые версии ТЗ с хешем; гейт перехода задачи в `READY`. |
| D2 | AI опционален | §1.3, §3, §20, §24 | AI — изолированный модуль за интерфейсом; ядро не импортирует `ai`; приложение стартует при `AI_ENABLED=false` без ключа. |
| D3 | Жёсткий бюджет $50/мес на Backend | §22 | Транзакционное резервирование стоимости до запроса; сериализация по строке бюджетного периода; idempotency. |
| D4 | Проверка прав в каждой операции | §6.3, §28 | Авторизация в сервисном слое (не только HTTP), общий `authz` для HTTP/Telegram/воркеров. |
| D5 | Изоляция проектов | §2.3 | `project_id` во всех проектных таблицах; все запросы фильтруются scope'ом актора. |
| D6 | Facts vs Hypotheses, доказательства | §14.8–14.11 | Нормализованная Timeline, неизменяемые evidence с хешем, классификация findings. |
| D7 | Нет произвольного shell / неодобренных изменений | §15–18 | Restricted Executor с allowlist, Approval Manager с одноразовым approval, привязанным к payload hash. |
| D8 | Full auditability | §34.9 | Append-only `audit_logs`, история задач, события согласований. |
| D9 | Простая эксплуатация на личном VPS | §4 | Modular Monolith, один Go-бинарник, PostgreSQL как единственное хранилище и очередь. Без Redis/Kafka/K8s. |

---

## 2. Обзор системы (C4 — Context)

```text
                     ┌──────────────────────────┐
   OWNER / ADMIN /   │      Web Dashboard        │  React + TS + Vite (статические файлы)
   DEVELOPER /  ───► │  (браузер, HTTPS)         │
   REPORTER / VIEWER └────────────┬─────────────┘
                                  │ REST /api/v1 (cookie session)
   Telegram users ──► Telegram ◄──┤
                      Bot API     │ long polling (исходящие запросы)
                                  ▼
                     ┌──────────────────────────┐
   Customer contact  │  personal-ai-manager      │──► amoCRM API   (read-only)
   (review link) ──► │  (Go modular monolith)    │──► HH.ru API    (read-only)
                     │                          │──► Git hosting  (read-only clone/fetch)
                     │                          │──► Anthropic API (только если AI_ENABLED)
                     └────────────┬─────────────┘
                                  │ pgx
                                  ▼
                     ┌──────────────────────────┐
                     │      PostgreSQL           │  данные + очереди + FTS + audit
                     └──────────────────────────┘
```

Все внешние интеграции инициируются приложением (исходящие запросы). Входящий трафик — только HTTPS к Nginx (Dashboard + API + страница согласования для заказчика). Telegram webhook в MVP не используется (§4: long polling).

---

## 3. Контейнеры (C4 — Container) и развёртывание

```text
VPS (Ubuntu 24.04)
└── docker compose
    ├── nginx            :443/:80  TLS (Let's Encrypt), статика dashboard, reverse proxy /api → app
    ├── app              :8080     Go-бинарник: HTTP API + Telegram poller + background workers
    │                              (non-root, read-only rootfs, distroless)
    ├── postgres         (internal) PostgreSQL 18, volume pgdata, порт наружу НЕ публикуется
    ├── backup           (internal) pg_dump по расписанию → volume backups (+ опционально offsite)
    └── docker-proxy     (internal, опционально, Phase 15) read-only прокси к docker.sock
                                    только GET /containers, /info, /version — для DevOps Diagnostics
```

Решения:

- **Один процесс `app`** запускает HTTP-сервер, Telegram long poller и воркеры. Роли можно разнести флагами (`--role=api,telegram,workers`), но в MVP — один процесс, одна реплика. Это упрощает гарантии «один poller Telegram» и «один планировщик бюджета».
- **docker.sock в `app` не монтируется** (это root-эквивалент, противоречит §18). Для диагностики Docker используется отдельный read-only прокси (см. SECURITY_DESIGN §9, RISK R-07).
- Метрики хоста (CPU/RAM/Disk) читаются из смонтированных read-only `/proc` и `/sys` хоста либо через минимальный агент — **[OQ-19]**.
- Frontend собирается в CI/на этапе сборки образа nginx (multi-stage build) — отдельного Node-процесса в рантайме нет.

---

## 4. Структура репозитория

Корень репозитория — текущая папка `task_ai_manager/` (в ТЗ — `personal-ai-manager/`). Go module path — `github.com/<owner>/personal-ai-manager` **[OQ-1]**.

```text
task_ai_manager/
├── cmd/
│   └── server/                 main.go — wiring, graceful shutdown, subcommands
│                               (serve | migrate | bootstrap-owner | create-invite)
├── internal/
│   ├── platform/               технические общие пакеты (не бизнес-логика)
│   │   ├── config/             загрузка/валидация env
│   │   ├── database/           pgx pool, WithTx, sqlc querier, миграции (embed)
│   │   ├── logging/            slog + redaction handler
│   │   ├── httpx/              router (chi), middleware, error mapping, pagination
│   │   ├── clock/              Clock interface (тестируемое время, Asia/Almaty)
│   │   ├── ids/                UUIDv7, человеко-читаемые ключи (PRJ-12, CHG-000045)
│   │   ├── crypto/             AES-GCM шифрование секретов, хеши, canonical JSON
│   │   ├── redact/             детектор/маскировщик секретов (общий для логов, сканера, AI)
│   │   ├── jobs/               DB-backed очередь (SKIP LOCKED), планировщик
│   │   └── outbox/             доменные события → system_events → подписчики
│   ├── auth/                   сессии, логин, invitation redemption
│   ├── users/                  пользователи, роли, деактивация
│   ├── permissions/            authz: Require(actor, perm, scope), роль-шаблоны
│   ├── audit/                  append-only audit log, access_audit_logs
│   ├── projects/               проекты, участники, settings, execution policy
│   ├── repositories/           реестр репозиториев, clone/fetch (read-only)
│   ├── intelligence/           Repository Scanner (§8): структура, символы, роуты  [в ТЗ — часть repositories]
│   ├── knowledge/              Project Knowledge Base + PostgreSQL FTS
│   ├── customers/              заказчики и контакты  [в ТЗ — часть requirements]
│   ├── requirements/           customer requests, requirements, clarifications
│   ├── specifications/         ТЗ, версии, секции, internal review
│   ├── customerapproval/       отправка на согласование, решения заказчика, evidence
│   ├── tasks/                  задачи, state machine, история, kanban
│   ├── investigations/         расследования, data collection engine, findings, reports
│   ├── timeline/               нормализация событий, корреляция, сортировка
│   ├── evidence/               неизменяемое хранилище доказательств
│   ├── connectors/             ExternalSystemConnector + registry
│   │   ├── amocrm/
│   │   ├── hh/
│   │   └── mock/
│   ├── changes/                Change Manager
│   ├── approvals/              технический Approval Manager
│   ├── executor/               Restricted Executor (allowlist)
│   ├── devops/                 диагностика VPS
│   ├── notifications/          notification outbox, preferences, рендер сообщений
│   ├── telegram/               транспорт: poller, команды, callback'и (без бизнес-логики)
│   └── ai/                     ОПЦИОНАЛЬНЫЙ слой
│       ├── provider/           AIProvider interface, mock/, anthropic/
│       ├── router/             Model Router + escalation
│       ├── budget/             бюджетные периоды, резервирование, пороги
│       ├── usage/              учёт ai_runs, отчёты
│       ├── queue/              ai_processing_queue worker, circuit breaker
│       ├── contextbuilder/     сборка ограниченного контекста под задачу (§23.1)
│       └── cache/              ai_cache
├── migrations/                 NNNN_name.sql (goose-формат, embed в бинарник)
├── queries/                    *.sql для sqlc (по модулям)
├── web/dashboard/              React + TS + Vite
├── deployments/                Dockerfile(s), nginx.conf, compose override, backup scripts
├── docs/                       эти документы
├── tests/                      integration / e2e (testcontainers или compose-based)
├── docker-compose.yml
├── CHANGE_LOG.md               временный журнал изменений (до Phase 11)
└── README.md
```

Отклонения от предложенной в ТЗ структуры (§5), требуют подтверждения **[OQ-2]**:
- `internal/config`, `internal/database` перенесены в `internal/platform/` вместе с другими техническими пакетами — чтобы отделить инфраструктуру от бизнес-модулей.
- Выделены `customers/` (заказчики — самостоятельная сущность, на неё ссылаются requirements, specifications, customerapproval) и `intelligence/` (сканер — тяжёлый самостоятельный компонент; `repositories/` остаётся реестром подключений).
- Добавлен `ai/contextbuilder` и `ai/cache` (§23.1, §23.2).

---

## 5. Слои и правила зависимостей

Каждый бизнес-модуль внутри устроен одинаково:

```text
internal/<module>/
├── domain.go        типы, статусы, инварианты, state machine (чистый Go, без I/O)
├── service.go       use cases; проверка прав; транзакции; публикация событий
├── store.go         интерфейс хранилища + реализация на sqlc/pgx
├── http.go          REST-хендлеры (тонкие: decode → service → encode)
├── events.go        доменные события модуля
└── *_test.go
```

Правила (проверяются линтером `depguard`/`go-arch-lint` в CI):

1. `domain` не импортирует ничего, кроме stdlib и `platform/ids`, `platform/clock`.
2. Транспорт (`http.go`, `internal/telegram`) вызывает **только** сервисы. Бизнес-логики в транспорте нет (§5: «бизнес-логика не должна напрямую зависеть от Telegram»).
3. Модули общаются через **интерфейсы, объявленные потребителем** (Go-идиома «accept interfaces»). Например, `tasks` объявляет `type SpecApprovalChecker interface { HasApprovedVersion(ctx, specID) (bool, error) }`, реализацию даёт `customerapproval`.
4. **Ни один модуль ядра не импортирует `internal/ai`.** Ядро публикует события/ставит задания в очередь; `ai` подписывается и пишет результаты обратно через публичные сервисы ядра (как «предложение», которое человек принимает). Если `AI_ENABLED=false`, модуль `ai` подключается в режиме `Disabled` и не регистрирует воркеры.
5. Межмодульные синхронные вызовы в одной транзакции разрешены через `database.WithTx(ctx, fn)` — транзакция передаётся через `context.Context` (`database.Querier(ctx)`), чтобы гейты (например, «задача → READY требует APPROVED ТЗ») проверялись атомарно.
6. Асинхронные реакции (уведомления, AI-анализ, индексация knowledge) — через **transactional outbox**: событие пишется в `system_events` в той же транзакции, что и изменение; диспетчер доставляет подписчикам at-least-once; подписчики идемпотентны.

---

## 6. Сквозные механизмы

### 6.1. Actor и авторизация

```go
type Actor struct {
    UserID    uuid.UUID
    Role      Role          // OWNER | ADMIN | DEVELOPER | REPORTER | VIEWER | SYSTEM
    Channel   Channel       // WEB | TELEGRAM | CUSTOMER_LINK | SYSTEM
    RequestID string
    SessionID *uuid.UUID
}
```

- Актор кладётся в `context` транспортным слоем после аутентификации.
- Каждый метод сервиса начинается с `authz.Require(ctx, perm, scope)`; scope — глобальный или `ProjectScope(projectID)`.
- Пользователь перечитывается из БД (или из короткого кеша ≤ 5 c, инвалидируемого событием деактивации) — деактивация действует немедленно (§6.3).
- Отказ → `ErrForbidden` + запись в `access_audit_logs` (§6.3: «все попытки несанкционированного доступа логируются»).
- Воркеры работают от имени `SYSTEM`-актора с явно ограниченным набором прав; AI-воркер — от имени пользователя, инициировавшего AI-операцию (для проверки `can_use_ai` и per-user лимитов).

Модель прав детально — SECURITY_DESIGN §3.

### 6.2. Транзакции и конкурентность

- Уровень изоляции по умолчанию `READ COMMITTED`; критические инварианты защищаются **явными блокировками строк** (`SELECT ... FOR UPDATE`) или условными `UPDATE ... WHERE <state> RETURNING`:
  - бюджет AI — блокировка строки `ai_budget_periods` текущего периода;
  - одноразовость технического approval — `UPDATE approvals SET consumed_at = now() WHERE id=$1 AND consumed_at IS NULL AND expires_at > now()`;
  - переходы статусов — `UPDATE ... WHERE id=$1 AND status=$expected` (optimistic, + `version` колонка для редактируемых сущностей).
- Неизменяемость (approved spec versions, evidence, audit) — дополнительно защищена триггерами БД (defense in depth).

### 6.3. Idempotency

- HTTP: заголовок `Idempotency-Key` для всех POST, создающих сущности; таблица `idempotency_keys(scope, key, request_hash, response_status, response_body, expires_at)`. Повтор с тем же ключом и тем же телом → тот же ответ; с другим телом → `409`.
- Задачи: `tasks.idempotency_key` UNIQUE в рамках проекта (§10.4).
- Telegram: `telegram_updates.update_id` UNIQUE — апдейт обрабатывается не более одного раза.
- AI: `ai_runs.idempotency_key` UNIQUE — защита от повторного списания (§30).
- Outbox/jobs: подписчики хранят `processed_event_id`.

### 6.4. Фоновые задания (без Redis)

`platform/jobs` — очередь в PostgreSQL:

```sql
SELECT id, kind, payload FROM jobs
WHERE status = 'PENDING' AND run_at <= now()
ORDER BY priority, run_at
FOR UPDATE SKIP LOCKED
LIMIT $1;
```

- Ретраи с exponential backoff + jitter, `max_attempts`, dead-letter статус `FAILED`.
- Lease (`locked_until`) — задание, «зависшее» после падения процесса, возвращается в очередь.
- Периодические задачи (планировщик): открытие бюджетного периода (1-е число, Asia/Almaty), health checks провайдеров, бэкап-проверки, инкрементальный скан репозиториев, очистка истёкших сессий/idempotency keys.
- Отдельная таблица `ai_processing_queue` — для AI (свои приоритеты P1/P2/P3 и связка с бюджетом), обрабатывается тем же механизмом.

### 6.5. Время

- Все timestamps — `timestamptz`, хранятся в UTC (§14.8).
- `users.timezone` (по умолчанию `Asia/Almaty`) — для отображения; конвертация на frontend и в Telegram-рендерере.
- Бюджетный период вычисляется в `Asia/Almaty` (§22.12) через `platform/clock` — тестируется подменой часов.

### 6.6. Логирование и наблюдаемость

- `log/slog` JSON; обязательные поля: `request_id`, `actor_id`, `module`, `project_id` (если есть).
- `redact`-handler маскирует значения по ключам (`password`, `token`, `authorization`, `api_key`, `secret`, `cookie`) и по паттернам (см. SECURITY_DESIGN §7).
- Health: `GET /healthz` (liveness), `GET /readyz` (DB + версия миграций), `GET /api/v1/system/health` (детально, требует прав).
- Метрики: in-process счётчики, отображаемые в System Health (Prometheus — вне MVP **[OQ-20]**).

### 6.7. Конфигурация

Только env-переменные (12-factor), валидация при старте; ошибка конфигурации → процесс не стартует, кроме AI-настроек: некорректная AI-конфигурация переводит AI в `AI_DISABLED` с предупреждением, ядро стартует (D2).

```env
APP_ENV=production
APP_BASE_URL=https://pam.example.com
HTTP_ADDR=:8080
DATABASE_URL=postgres://...
APP_ENCRYPTION_KEY=base64(32 bytes)        # шифрование секретов коннекторов
APP_ENCRYPTION_KEY_ID=k1
SESSION_TTL=168h
TELEGRAM_ENABLED=true
TELEGRAM_BOT_TOKEN=...
DEFAULT_TIMEZONE=Asia/Almaty
AI_ENABLED=false                           # по умолчанию выключен
AI_PROVIDER=mock|anthropic
ANTHROPIC_API_KEY=
AI_MONTHLY_BUDGET_USD=50
AI_DAILY_BUDGET_USD=
AI_DEFAULT_MODEL=claude-sonnet-5            # [OQ-12]
AI_COMPLEX_MODEL=claude-opus-4-8            # [OQ-12]
```

Изменяемые в рантайме настройки (бюджет, распределение, цены моделей, маршрутизация, execution policy) хранятся в БД и редактируются OWNER через Dashboard. Env задаёт только начальные значения (seed) — §21.1 «не зашивать тарифы в бизнес-логику».

---

## 7. Ключевые модули

### 7.1. Auth / Users / Permissions

- Invitation-only: OWNER создаётся командой `server bootstrap-owner` (один раз; повторный запуск отказывает, если OWNER уже есть). Остальные — только по приглашению.
- Способ входа в Dashboard **[OQ-3]**, по умолчанию: **одноразовый код через Telegram-бота** — пользователь вводит username/Telegram ID, бот присылает код (6 цифр, TTL 5 мин, 5 попыток), после чего выдаётся сессия. Telegram ID — неизменяемый внешний идентификатор (§6.3), пароли не хранятся.
- Сессии серверные (`user_sessions`, хранится SHA-256 токена), cookie `HttpOnly; Secure; SameSite=Strict`.
- Подробно — SECURITY_DESIGN §2–3.

### 7.2. Projects

- CRUD, архивирование (soft: `status=ARCHIVED`, данные read-only), участники с ролью в проекте, project permissions, `project_settings` (execution policy по типам действий, требования к ТЗ по типам задач, бюджет AI проекта).
- Execution Policy (§15): `SELF_SERVICE | AI_PREPARE | AI_EXECUTE | BLOCKED`, по умолчанию `SELF_SERVICE`, задаётся на уровне `(project, action_type)`. Изменение — только OWNER.
- Исключённые проекты (§2.2) — никакого автообнаружения; создать проект может только `can_manage_projects`. Список «запрещённых имён/хостов» (Talimger, Bilim Shynyna, Globalink, корпоративные домены) хранится в `system_settings.denylist` и проверяется при подключении репозитория — предупреждение + требование явного подтверждения OWNER **[OQ-4]**.

### 7.3. Tasks

State machine (§10.2). Разрешённые переходы:

```text
PENDING ──► BACKLOG ──► READY ──► IN_PROGRESS ──► AI_REVIEW ──► HUMAN_REVIEW ──► DONE
   │           │          │           │  ▲             │              │
   │           │          │           ▼  │             └──────────────┤ (возврат в IN_PROGRESS)
   │           │          │     WAITING_FOR_USER                      │
   │           │          │           │                               │
   └───────────┴──────────┴───────────┴─────► BLOCKED ◄───────────────┘ (возврат в предыдущий статус)
   любой не терминальный ─────────────────────► CANCELLED
```

- `PENDING` — создана (например, из Telegram), ждёт подтверждения/триажа.
- **Гейт Customer Approval (D1):** переход в `READY` (и любой статус после него) для задач, требующих ТЗ, разрешён только если `tasks.specification_id` указывает на ТЗ с версией в статусе `APPROVED`. Какие типы требуют ТЗ — `project_settings.spec_required_task_types`, по умолчанию `BUG, FEATURE, IMPROVEMENT` **[OQ-7]**.
- **Аварийное исключение (§13.5):** переход в `IN_PROGRESS` без APPROVED ТЗ возможен только при наличии `emergency_authorization` (отдельная сущность: incident, обоснование, кто разрешил, срок). Система автоматически создаёт обязательные follow-up: incident-запись, задачу «post-incident specification», и не даёт закрыть задачу в `DONE`, пока post-incident ТЗ не получит требуемое согласование **[OQ-8]**.
- `AI_REVIEW` пропускается (`IN_PROGRESS → HUMAN_REVIEW`), если AI выключен — Fallback Mode.
- Каждое изменение → `task_events` (история §10.4) в той же транзакции.

### 7.4. Customers / Requirements

- `customers`, `customer_contacts` (контакт может быть привязан к пользователю платформы и/или Telegram ID; флаг `is_authorized_approver` для конкретного проекта).
- `customer_requests` (исходный запрос, §11.2) → `requirements` (структурированные требования) → `requirement_clarifications` / `requirement_answers` (история уточнений, §12.3).
- Requirement Analysis (§11.3) в MVP детерминированный: поиск дубликатов через FTS по проекту, чек-лист обязательных полей по типу запроса, ссылки на существующие ТЗ/задачи. AI (если включён) добавляет предложения, помеченные как AI-generated.

### 7.5. Specifications

Workflow §12.1 реализуется как state machine **версии** ТЗ:

```text
DRAFT → ANALYSIS → CLARIFICATION → INTERNAL_REVIEW → PENDING_CUSTOMER_APPROVAL ─┬─► APPROVED
  ▲                    ▲   │                                                     ├─► CHANGES_REQUESTED ─► (новая версия DRAFT)
  └────────────────────┴───┘                                                     └─► REJECTED
при создании новой версии предыдущая APPROVED → SUPERSEDED (после утверждения новой)
```

- `feature_specs` — «документ» (стабильный ID, проект, задача, тип BUG/FEATURE/...).
- `spec_versions` — версии (номер 1..n). Содержимое — набор `specification_sections` с фиксированными ключами (28 разделов §12.2 + 7 для BUG).
- **Заморозка:** при переходе в `PENDING_CUSTOMER_APPROVAL` версия замораживается — вычисляется `content_hash = SHA-256(canonical JSON всех секций + метаданных)`; дальнейшие UPDATE секций и версии запрещены триггером. Заказчик видит ровно этот документ; решение записывается с этим хешем. Это сильнее требования §13.3 (неизменна только утверждённая версия), но гарантирует, что утверждается именно то, что было показано **[OQ-9]**.
- Изменение требований после утверждения → новая версия → повторное согласование (§13.3).
- Internal Review — внутреннее техническое подтверждение (`spec_reviews`), отдельное от Customer Approval (§13.4).
- Экспорт ТЗ: Markdown + HTML (печать в PDF из браузера) в MVP **[OQ-17]**.

### 7.6. Customer Approval

Отдельный модуль, не путать с техническим `approvals` (§13, §16).

- `customer_approvals` — запрос на согласование конкретной `spec_version_id` у конкретного `customer_contact`.
- Каналы (`approval_channel`) **[OQ-5]**:
  - `CUSTOMER_LINK` (по умолчанию) — заказчику отправляется ссылка `https://.../review/<token>` (token 256 бит, хранится хеш, TTL 14 дней, привязан к версии и контакту). Страница показывает документ и хеш; решение: Approve / Request changes (+ комментарий). Фиксируются IP, User-Agent, время.
  - `TELEGRAM` — если контакт связан с Telegram ID: сообщение со ссылкой на документ и кнопками; callback перепроверяет, что нажал именно этот Telegram ID.
  - `DASHBOARD_USER` — если контакт является пользователем платформы с `can_approve_customer_specification` в проекте.
  - `RECORDED_EXTERNAL` — фиксация решения, полученного вне системы (email/подписанный документ) с обязательным вложением-доказательством. **Только если OWNER явно разрешит этот канал** — риск подмены заказчика (§13.4).
- **Правило §13.4:** решение принимает только контакт заказчика с `is_authorized_approver=true`. OWNER/ADMIN не могут нажать «Approve» за заказчика; даже OWNER-аккаунт может быть approver'ом только если он явно зарегистрирован контактом этого заказчика (личные проекты) — и это видно в evidence.
- После `APPROVED`: связанная задача может перейти в `READY`; в knowledge base создаётся запись типа `Specifications`; уведомления.
- Evidence (§13.3) — `customer_approval_events` (append-only) + поля решения в `customer_approvals`.

### 7.7. Investigations / Timeline / Evidence / Connectors

```text
create investigation ─► check permissions ─► check connection ─► validate object & period
        │
        ▼
DataCollectionEngine (job): для каждого data source
   connector.GetObject → GetHistory (pagination, rate limit) → GetRelatedObjects
        │  каждый сырой ответ → evidence (sanitized, sha256, immutable)
        ▼
Normalizer: сырые события → investigation_events (occurred_at / sent_at / received_at / processed_at)
        ▼
Correlator: точное совпадение ID → link(EXACT) ; только время → link(TIME_PROXIMITY, hypothesis)
        ▼
Findings: FACT (≥1 evidence ref) | HYPOTHESIS | UNKNOWN ; missing evidence фиксируется явно
        ▼
ReportGenerator: детерминированный отчёт (20 разделов §14.12) + опц. AI-интерпретация (помечена)
```

- Интерфейс коннектора — как в §14.6, плюс `Capabilities()` (что реально умеет данный API/токен) и `Name()`. Все коннекторы read-only: HTTP-клиент коннектора физически разрешает только GET (и POST только для OAuth token refresh) — §14.7.
- Rate limiting: token bucket на коннектор/подключение; ретраи только для 429/5xx/сетевых ошибок с backoff и лимитом; учёт квоты (`api_quota_usage`).
- `MockConnector` — детерминированные фикстуры (сценарии: успех, пустая история, 429, частичные данные, рассинхрон времени) — основа тестов и MVP (§32 п.17).
- amoCRM/HH — Phase 10; точный набор эндпоинтов определяется по официальной документации и правам интеграции **[OQ-15], [OQ-16]**. Нельзя предполагать полную историю (§14.4).
- Backend Log Analysis (§14.10): в MVP — загрузка лог-файлов как evidence вручную и парсинг JSON-логов с извлечением `request_id`/`correlation_id`; подключение к живым логам — позже **[OQ-18]**.
- Связь с Task Manager (§14.14): из finding/report создаётся BUG/IMPROVEMENT/FEATURE с `investigation_id`; дедупликация по `(investigation_id, finding_id)` и FTS-поиску похожих задач.

### 7.8. Changes / Approvals / Executor

- **Change Manager** (§17): любое изменение регистрируется с `task_id` (NOT NULL). AI-изменения без `task_id` и `change_id` невозможны на уровне схемы.
- **Approval Manager** (§16): `prepare` → риск-классификация (детерминированные правила по типу действия/окружению/execution policy) → неизменяемый payload (canonical JSON) + `payload_hash` → approver → `consume` (атомарно, одноразово, проверка срока, повторная проверка прав и хеша) → execute → result. Для `HIGH/CRITICAL` — approver ≠ инициатор (независимый approver).
- **Restricted Executor** (§18): реестр именованных команд (`docker.ps`, `docker.logs`, `systemctl.status nginx` и т.п.) со схемой параметров, фиксированным argv (`exec.Command` без shell), таймаутами, лимитом вывода, редакцией секретов. Произвольных команд нет. В MVP — только read-only диагностика; мутирующие команды — после Phase 15 и только через Approval Manager.

### 7.9. Notifications / Telegram

- Сервисы публикуют доменные события; `notifications` подписывается, применяет `notification_preferences`, пишет в outbox `notifications` (статус, попытки), воркер отправляет через `telegram.Sender`.
- Telegram-сообщение — краткая информация + ссылка на Dashboard (§25); полные отчёты/диффы — только в Dashboard.
- Telegram-транспорт:
  - long polling, `offset` хранится в БД; апдейты пишутся в `telegram_updates` (UNIQUE update_id) → обработка;
  - команды: `/start`, `/bug`, `/feature`, `/task`, `/my`, `/status <id>`, `/login`, `/help` (финальный список — Phase 5);
  - многошаговые диалоги (создание BUG) — состояние в `conversations`/`messages`;
  - **callback_data** содержит только короткий непрозрачный ID записи `telegram_callbacks` (лимит 64 байта); при нажатии перепроверяются пользователь, его статус, права и актуальность действия;
  - неизвестный Telegram ID → вежливый отказ + `access_audit_logs`.

### 7.10. Project Intelligence & Knowledge

- Репозиторий подключается вручную: URL + read-only deploy key/токен (шифруется) **[OQ-14]**. Клонирование в volume `repos/` (`git clone --filter=blob:none`), затем `git fetch`.
- Scanner детерминированный (работает без AI, §8): обход дерева, `.gitignore`, языки по расширениям, фреймворки по манифестам (`go.mod`, `package.json`, `composer.json`, `requirements.txt`, `pyproject.toml` ...), миграции/схемы по путям и шаблонам, API routes — эвристики под фреймворки; символы Go — через `go/parser` (точно), остальные языки — regex-эвристики в MVP (tree-sitter требует cgo — **[OQ-21]**).
- Incremental: `git diff --name-status <last_sha>..<new_sha>` → пересканировать только изменённые файлы.
- **Секреты:** файлы по denylist (`.env*`, `*.pem`, `*.key`, `id_rsa*`, `*.p12`, `credentials*.json`, `secrets.*`, `*.kdbx` ...) не читаются вообще; в остальных — `redact` до сохранения сниппетов. В AI контекст попадает только то, что прошло redaction (§8).
- Knowledge Base — `project_knowledge` с `tsvector` (конфигурации `russian` + `english`, GIN-индекс) (§9). pgvector — не в MVP.

### 7.11. AI (опциональный слой)

```text
             ┌──────────── core modules ────────────┐
             │ tasks / specs / investigations / ...  │
             └──────┬───────────────────────▲────────┘
     domain events  │                       │ результаты как ПРЕДЛОЖЕНИЯ (ai_generated=true)
                    ▼                       │ (человек принимает/отклоняет)
          ai_processing_queue ──► AI Worker ─┘
                                     │
          ContextBuilder (redacted, bounded) ─► Router ─► Budget.Reserve ─► Provider ─► Budget.Settle
                                                │                         │
                                         ai_operation_routes        Mock | Anthropic
                                         ai_model_pricing           circuit breaker, retries
```

- **AIProvider** — интерфейс провайдера; низкоуровневый контракт **[OQ-11]**: вместо 4 «бизнес-методов» из §20.1 провайдер реализует один `Complete(ctx, CompletionRequest) (CompletionResponse, error)` с моделью, промптом, лимитом output, structured output schema и фактическим usage. Бизнес-операции (`AnalyzeTask`, `GenerateSpec`, `ReviewCode`, `InvestigateCase`) реализуются в `ai/operations` поверх него. Причина: промпты, бюджет и маршрутизация не должны дублироваться в каждом провайдере; добавление провайдера = один метод. Интерфейс из §20.1 сохраняется как фасад для ядра.
- **MockAIProvider** — без сети, детерминированные ответы по сценариям (успех / ошибка / таймаут / 429 / budget), все ответы помечены `is_test=true` и в UI отображаются как тестовые (§3.1).
- **AnthropicProvider** — официальный Go SDK `github.com/anthropics/anthropic-sdk-go`; usage из ответа (`input_tokens`, `output_tokens`, `cache_creation_input_tokens`, `cache_read_input_tokens`) — источник фактической стоимости (§22.8).
- **Router** — выбор модели по `ai_operation_routes` (operation → default model, escalation model, max output tokens, priority) + бюджет + доступность; эскалация Sonnet → Opus только по правилам §21.3 с записью причины, видимой пользователю.
- **Budget** — см. §8 ниже.
- **Режимы** (§24): `AI_DISABLED | AI_AVAILABLE | AI_UNAVAILABLE | AI_BUDGET_EXCEEDED | FALLBACK_MODE` — вычисляемое состояние, отображается в Dashboard (AI Settings/AI Usage показывают реальный статус, §26).
- **Защита от prompt injection** — SECURITY_DESIGN §8: недоверенные данные в разграниченных блоках, AI не имеет инструментов исполнения, результаты — только предложения, structured output валидируется.
- После восстановления AI задания обрабатываются без дублирования (idempotency key = `operation + subject_id + input_hash`); AI никогда автоматически не выполняет изменения (§24).

---

## 8. AI Budget Enforcement (D3) — алгоритм

```text
Reserve(op, user, project, estimate):
  BEGIN
    period := SELECT * FROM ai_budget_periods WHERE period_start = current_month(Asia/Almaty) FOR UPDATE
              (создать, если нет — открытие периода)
    if exists ai_runs.idempotency_key = key → RETURN existing (без повторного резерва)
    est := estimate_input_tokens × in_price + max_output_tokens × out_price     -- верхняя граница
    check: period.spent + period.reserved + est ≤ period.total_limit            -- жёсткий лимит $50
    check: category soft limit (sonnet/opus) или разрешённое исключение
    check: reserve-only rule при ≥90% (только P1)
    check: ≥80% → необязательные Opus запрещены
    check: user/day, user/month, user/model, user/operation лимиты
    check: project лимит
    INSERT ai_runs(status=RESERVED, reserved_cost=est, ...)
    UPDATE ai_budget_periods SET reserved = reserved + est
  COMMIT
  → вызов провайдера ВНЕ транзакции (с max_tokens = зарезервированным лимитом)

Settle(run, usage):
  BEGIN
    lock period FOR UPDATE
    actual := cost(usage, pricing snapshot)   -- input, output, cache write, cache read отдельно
    UPDATE ai_runs SET status=SUCCEEDED|FAILED, actual_cost=actual, ...
    UPDATE ai_budget_periods SET reserved = reserved - run.reserved_cost, spent = spent + actual
    пересечение порогов 50/70/80/90/100% → событие BudgetThresholdReached (один раз на порог/период)
  COMMIT
```

- Деньги — целые **микро-доллары** (`BIGINT`, 1 USD = 1 000 000), без float. Округление стоимости — вверх.
- Сериализация через блокировку строки периода исключает обход лимита параллельными запросами (§22.6, §30).
- Резерв по верхней границе гарантирует непревышение лимита даже при максимальном ответе. Остаток резерва освобождается при Settle.
- «Зависшие» резервы (процесс упал) освобождаются воркером по таймауту; фактическая стоимость таких запросов — `UNKNOWN`, резерв считается потраченным до ручной сверки (консервативно).
- Сброс периода = создание новой строки `ai_budget_periods`; история не удаляется (§22.12).
- Повышение общего лимита выше $50 — только OWNER с явным подтверждением (двухшаговое действие с аудитом).

---

## 9. Основные потоки

### 9.1. От запроса заказчика до READY

```text
REPORTER/OWNER: создаёт customer_request (Dashboard/Telegram)
  → requirements: анализ (дубликаты FTS, недостающие поля) → clarifications (вопросы)
  → заказчик/репортер отвечает → requirements обновлены (история)
  → specifications: feature_spec + version 1 (DRAFT) → секции заполняются (вручную / AI-предложение)
  → INTERNAL_REVIEW (DEVELOPER/OWNER, spec_reviews)
  → submit for customer approval (can_submit_customer_approval): версия заморожена, hash
  → customer_approvals: ссылка/Telegram → решение заказчика
       ├ APPROVED → evidence, событие → task может перейти в READY
       └ CHANGES_REQUESTED → remarks → новая версия (DRAFT, копия секций) → цикл
```

### 9.2. Расследование

```text
can_create_investigation → investigation(CREATED)
  → нет доступа/подключения → WAITING_FOR_ACCESS
  → job DataCollection → COLLECTING_DATA → DATA_COLLECTION_COMPLETED
  → normalize + correlate → ANALYZING → findings
  → не хватает данных → WAITING_FOR_ADDITIONAL_DATA
  → report → REPORT_READY → ROOT_CAUSE_CONFIRMED | ROOT_CAUSE_NOT_CONFIRMED → CLOSED
  → создать BUG/IMPROVEMENT/FEATURE (дедупликация) → поток 9.1
```

### 9.3. Чувствительное техническое действие

```text
change (PROPOSED, task_id) → approvals.prepare(payload) → WAITING_APPROVAL
  → approver (независимый для HIGH) approve → approvals.consume (атомарно, хеш, срок, права)
  → executor.run(allowlisted command) → change COMPLETED|FAILED|PARTIALLY_COMPLETED → отчёт
```

---

## 10. Frontend

- React 19 + TypeScript + Vite; React Router; TanStack Query (кеш серверного состояния); формы — React Hook Form + Zod; UI-кит — **[OQ-22]** (по умолчанию: Mantine — готовые таблицы/формы/канбан-примитивы).
- Типы API генерируются из OpenAPI (`openapi-typescript`), OpenAPI-файл — источник правды, поддерживается вместе с backend (Phase 1).
- Kanban — drag&drop (`@dnd-kit`), каждый перенос = вызов `POST /tasks/{id}/transitions` (сервер может отказать гейтом D1 — UI показывает причину).
- Язык интерфейса — русский, с возможностью i18n **[OQ-23]**.
- Страница согласования для заказчика (`/review/:token`) — отдельный минимальный бандл без доступа к остальному приложению.

---

## 11. Тестирование (обзор)

- Unit: domain-пакеты (state machines, расчёт стоимости, роутинг, корреляция, нормализация времени, canonical hash) — чистые функции, табличные тесты.
- Integration: реальный PostgreSQL (testcontainers-go или compose-сервис `postgres-test`), каждая тест-функция в своей схеме/транзакции; REST через `httptest`; Telegram через fake Bot API сервер; коннекторы через MockConnector и `httptest`-фикстуры.
- Конкурентные тесты бюджета: N горутин одновременно резервируют, проверка непревышения лимита.
- AI-independent тесты (§30): запуск без ключа, `AI_DISABLED` → HTTP-клиент провайдера не создаётся (проверка через транспорт, падающий при любом вызове).
- E2E (Phase 16): Playwright по ключевым сценариям Dashboard.

---

## 12. Решения (ADR-лог, кратко)

| ADR | Решение | Альтернативы | Статус |
|---|---|---|---|
| ADR-001 | Modular Monolith, один бинарник | микросервисы (запрещены §4) | Принято ТЗ |
| ADR-002 | chi + pgx + sqlc (SQL-first, типобезопасные запросы) | GORM (не SQL-first), ручной pgx (больше кода) | Предложено [OQ-10] |
| ADR-003 | goose для миграций, embed в бинарник | golang-migrate, atlas | Предложено [OQ-10] |
| ADR-004 | Очереди и outbox в PostgreSQL (SKIP LOCKED) | Redis/Kafka (запрещены без необходимости) | Предложено |
| ADR-005 | Авторизация в сервисном слое, общий authz для всех каналов | только HTTP middleware (не покрывает Telegram/воркеры) | Предложено |
| ADR-006 | Деньги в микро-долларах BIGINT | NUMERIC + decimal lib, float (запрещено) | Предложено |
| ADR-007 | Заморозка версии ТЗ при отправке заказчику | заморозка только после APPROVED | Предложено [OQ-9] |
| ADR-008 | Низкоуровневый `AIProvider.Complete` + бизнес-операции сверху | 4 метода в каждом провайдере (§20.1) | Предложено [OQ-11] |
| ADR-009 | Вход в Dashboard через одноразовый код в Telegram | пароль + TOTP, Telegram Login Widget, magic link email | Предложено [OQ-3] |
| ADR-010 | UUIDv7 PK + человеко-читаемые ключи для отображения | serial, UUIDv4 | Предложено |
| ADR-011 | docker.sock не монтируется в app; read-only socket proxy | монтирование сокета | Предложено |
