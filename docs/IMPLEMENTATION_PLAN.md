# IMPLEMENTATION PLAN — Personal AI Development Manager

**Статус:** Phase 0 — Draft v0.1
**Связанные документы:** [ARCHITECTURE](ARCHITECTURE.md) · [OPEN_QUESTIONS](OPEN_QUESTIONS.md) · [RISK_REGISTER](RISK_REGISTER.md)

---

## 1. Принципы выполнения

1. **Фаза начинается только после подтверждения OWNER** (§33 ТЗ: «запросить подтверждение для архитектурных изменений»). Перед каждой фазой — короткий план (затрагиваемые модули, миграции, API, риски), после — отчёт (что сделано, файлы, тесты, непроверенное).
2. **Каждое изменение связано с Task ID** и записывается в [`CHANGE_LOG.md`](../CHANGE_LOG.md) до появления Change Manager (Phase 11), затем — в самой системе (§33 Change tracking).
3. **Definition of Done фазы:** код + миграции + unit/integration тесты зелёные + `go vet`/`golangci-lint`/`govulncheck` чисто + обновлены `openapi.yaml` и документация + запись в CHANGE_LOG + демонстрационный сценарий выполнен вручную. Нельзя заявлять «готово», если тесты не запускались (§33).
4. **Dashboard развивается инкрементально.** ТЗ ставит Dashboard в Phase 8, но для проверяемости предлагается **[OQ-29]**: каркас frontend (логин, layout, навигация) в Phase 2, а экраны — вместе с соответствующей backend-фазой. Phase 8 тогда = доводка UX, kanban drag&drop, сводные экраны. Если OWNER против — экраны делаются в Phase 8, а фазы 2–7 проверяются через API (Postman/HTTP-тесты).
5. AI-модули (Phase 13–14) не блокируют MVP; критерии 1–26 §32 достигаются без AI.

---

## 2. Фазы

### Phase 0 — Architecture Review ✅ (текущая)

**Результат:** `ARCHITECTURE.md`, `DATABASE_DESIGN.md`, `SECURITY_DESIGN.md`, `API_SPECIFICATION.md`, `IMPLEMENTATION_PLAN.md`, `OPEN_QUESTIONS.md`, `RISK_REGISTER.md`, `CHANGE_LOG.md`.
**Выход из фазы:** OWNER ответил на блокирующие вопросы для Phase 1–2 (OQ-1, OQ-2, OQ-3, OQ-6, OQ-10) или принял значения по умолчанию.

---

### Phase 1 — Foundation

**Задачи**
- `go mod init`, структура каталогов (ARCHITECTURE §4), `cmd/server` с подкомандами `serve`, `migrate`, `version`.
- `platform/config` (env, валидация, fail-fast; AI-настройки не блокируют старт).
- `platform/logging` (slog JSON + redaction handler) и `platform/redact` (базовые паттерны + тесты).
- `platform/database`: pgx pool, `WithTx`, sqlc-конфигурация, goose миграции (embed). Миграция `0001_platform`.
- `platform/httpx`: chi, middleware (request id, recover, логирование, лимит тела, таймауты, security headers, rate limiter), единый формат ошибок, курсорная пагинация.
- `platform/jobs` + `platform/outbox` (минимально: очередь, воркер-пул, планировщик, lease, backoff).
- `/healthz`, `/readyz`, graceful shutdown.
- `docker-compose.yml`: postgres, app, nginx (self-signed для dev), `.env.example`; Dockerfile multi-stage (distroless, non-root).
- `openapi.yaml` (скелет), Makefile/Taskfile: `lint`, `test`, `test-integration`, `migrate`, `run`.
- CI-конфиг (GitHub Actions или аналог **[OQ-30]**): lint, test, govulncheck, сборка образов.

**Тесты:** конфиг (валидные/невалидные env), redaction (табличные), jobs (конкурентный захват SKIP LOCKED, повтор после истечения lease), миграции up/down на чистой БД, health endpoints, **старт без AI-ключа** (§30).
**DoD-демо:** `docker compose up` → `/readyz` = 200; логи без секретов.

---

### Phase 2 — User Management & RBAC

**Задачи**
- Миграция `0002_users_access` + seed справочника прав и шаблонов ролей.
- `server bootstrap-owner`, `server create-invite` (CLI).
- `users`, `permissions` (authz engine, Actor в контексте), `auth` (коды входа через Telegram — отправка кода требует минимального Telegram sender, выносим `telegram.Sender` сюда; poller — Phase 5), сессии, CSRF, logout, деактивация с отзывом сессий.
- `audit` (audit_logs с hash chain, access_audit_logs).
- Приглашения (создание/отзыв/принятие через deep link — принятие требует poller → временно через CLI-эмуляцию или минимальный poller **[OQ-3]**).
- API §2–3. (Опц.) frontend-каркас: Vite + React + TS, логин, layout, страница пользователей.

**Тесты:** матрица authz (роль × право × scope), separation-of-duty правила, деактивация → мгновенный 401 на всех сессиях, rate limit входа, одноразовость кода/приглашения, неизменяемость telegram_id, логирование отказов.
**DoD-демо:** OWNER создан CLI, вход в Dashboard через код из Telegram, приглашение DEVELOPER, деактивация.

---

### Phase 3 — Project Management

**Задачи**
- Миграция `0003_projects`. Проекты, settings, execution policies (default SELF_SERVICE), участники, project permissions, архивирование (read-only).
- `secrets` (AES-GCM), реестр репозиториев (без сканирования), `test-connection` через `git ls-remote` (read-only), denylist исключённых проектов/хостов (§2.2).
- Фильтрация по доступным проектам во всех списках (base query helper).
- API §4, §5 (частично). Экраны: проекты, участники, настройки.

**Тесты:** изоляция (пользователь проекта A не видит B — по каждому эндпоинту), архив → запрет изменений, шифрование/дешифрование секретов + AAD, секрет никогда не в ответах/логах, denylist.

---

### Phase 4 — Task Manager

**Задачи**
- Миграция `0004_tasks`. CRUD, типы, приоритеты, state machine (ARCHITECTURE §7.3), `task_events` в той же транзакции, комментарии, чек-листы, зависимости (проверка циклов), вложения (локальный volume), назначения, idempotency, поиск дубликатов (FTS), Kanban API.
- Гейт D1 (READY требует APPROVED ТЗ) — интерфейс `SpecApprovalChecker`; до Phase 7 реализация «нет утверждённых ТЗ» → задачи требующих типов не могут перейти в READY (корректное строгое поведение) **[OQ-7]**.
- Emergency authorization (§13.5) — модель и гейт; follow-up создание — после Phase 6.
- Экраны: список задач, карточка, kanban.

**Тесты:** все допустимые/недопустимые переходы (табличные), гейт D1, история фиксирует каждое изменение, idempotency (повтор POST → одна задача), optimistic lock, REPORTER видит только свои задачи.

---

### Phase 5 — Telegram Bot & Fallback

**Задачи**
- Миграция `0005_telegram_notifications`. Long poller (offset в БД, `telegram_updates` для дедупликации), роутер команд, conversations (диалоги /bug, /feature, /task), `telegram_callbacks`, подтверждение перед созданием, показ похожих задач.
- Notifications: подписчики доменных событий → outbox → отправка, preferences, дедупликация (`dedup_key`), ретраи.
- Принятие приглашений через `/start inv_<token>`; коды входа.
- Fallback Mode-сценарии работают (AI ещё нет — система по определению в AI_DISABLED).

**Тесты:** fake Bot API сервер (httptest): повтор update_id не создаёт дубликат, callback чужого пользователя отклоняется, деактивированный пользователь — отказ, диалог прерывается/истекает, уведомления не дублируются при повторной доставке события.

---

### Phase 6 — Customer Requirements & Specifications

**Задачи**
- Миграции `0006`, `0007`. Заказчики, контакты, привязка к проектам, customer requests, requirements (+history), clarifications/answers, детерминированный анализ (дубликаты, недостающие поля, связанные объекты).
- Specifications: создание из запроса, шаблон секций (28 + 7 для BUG), редактирование секций, переходы версии, internal review, новые версии, diff версий, экспорт md/html.
- Экраны: заказчики, запросы, требования, редактор ТЗ (Markdown по секциям), история уточнений.

**Тесты:** версионирование (копирование секций, номер версии, одна открытая версия), секции BUG присутствуют только для BUG, история уточнений, анализ дубликатов.

---

### Phase 7 — Customer Approval

**Задачи**
- Миграция `0008`. Отправка на согласование (заморозка + canonical hash), каналы CUSTOMER_LINK и TELEGRAM (+ DASHBOARD_USER), публичная review-страница, решения (approve / request changes / reject), события-evidence, SUPERSEDED предыдущей APPROVED версии, уведомления, запись утверждённого ТЗ в knowledge.
- Реальная реализация `SpecApprovalChecker` → гейт READY работает (критерий §32 п.15).
- Post-incident ТЗ для emergency (§13.5).

**Тесты:** утверждённая версия неизменяема (сервис **и** триггер БД — прямой SQL UPDATE падает), решение только уполномоченным контактом, OWNER не может утвердить за заказчика, хеш в решении должен совпасть, одноразовость ссылки, истечение ссылки, request changes → новая версия → повторное согласование, гонка двух решений (только одно проходит).

---

### Phase 8 — Dashboard

**Задачи** (объём зависит от **[OQ-29]**): Overview, доводка всех экранов Phase 2–7, Kanban drag&drop с серверными гейтами, Users/Permissions (матрица прав), Audit Logs, Notifications, System Health (базовый), адаптивная вёрстка, страница review для заказчика (финальный дизайн).

**Тесты:** компонентные (Vitest + Testing Library) для ключевых форм; e2e smoke (Playwright) — вход, создание задачи, kanban-переход с отказом гейта, согласование ТЗ по ссылке.

---

### Phase 9 — Incident Investigation

**Задачи**
- Миграция `0009`. Investigation CRUD и статусы, реестр внешних систем/подключений, **MockConnector** (сценарии-фикстуры), Data Collection Engine (job, pagination, rate limit, retries, фиксация missing info), evidence storage (sanitized, sha256, inline/file), нормализация в timeline (4 вида времени, `sort_basis`), корреляция (EXACT / TIME_PROXIMITY=HYPOTHESIS), findings/hypotheses, Report Generator (20 разделов, md/html/json), создание задач из findings без дубликатов, загрузка логов и парсинг JSON-логов (request_id/correlation_id).
- Экраны: список/карточка расследования, timeline (фильтры, timezone), evidence viewer, findings, отчёт.

**Тесты:** нормализация timestamp (часовые пояса, отсутствующие поля, webhook received ≠ occurred), сортировка, корреляция по каждому ID-типу, «только время» → гипотеза, FACT без evidence запрещён, повторный сбор не дублирует события, evidence неизменяемы, read-only коннектор (попытка не-GET → ошибка), отчёт детерминирован (одинаковый вход → одинаковый хеш).

---

### Phase 10 — External Connectors

**Задачи**: AmoCRMConnector и HHConnector по официальной документации (OAuth 2.0, refresh, scopes), pagination, rate limits провайдеров, нормализация в общую модель, capabilities (что доступно с данными правами), health checks, мониторинг интеграций (System Health), SSRF-защита base_url.
**Зависит от:** доступов/тестовых аккаунтов **[OQ-15], [OQ-16]**.
**Тесты:** контрактные тесты на записанных (sanitized) ответах API, 401 → refresh → NEEDS_REAUTH, 429 + Retry-After, пустая история, частичные права.

---

### Phase 11 — Change Manager & Technical Approval

**Задачи**: миграция `0010`; changes (task_id обязателен), change files/reports, риск-классификация (правила), approvals (canonical payload, hash, срок, одноразовость, независимый approver, инвалидация при изменении payload), execution reports. Перенос записей `CHANGE_LOG.md` в систему (импорт).
**Тесты:** повторное потребление approval невозможно (конкурентный тест), истёкший approval, несовпадение хеша, approver = инициатор для HIGH → отказ, изменение без task_id невозможно (БД).

---

### Phase 12 — Project Intelligence

**Задачи**: миграция `0011`; clone/fetch (read-only), полный и инкрементальный скан, денилист секретов, языки/фреймворки/зависимости, миграции/схемы, API routes (эвристики), символы (Go — go/parser; прочие — regex **[OQ-21]**), документация/тесты, knowledge base + FTS, экран «структура проекта».
**Тесты:** фикстурные мини-репозитории (Go/chi, Node/express, PHP/Laravel, Python/FastAPI), секретные файлы не читаются, redaction в сниппетах, incremental скан затрагивает только изменённые файлы, выход за пределы каталога (symlink) заблокирован.

---

### Phase 13 — Optional AI Integration

**Задачи**: миграция `0012` (часть); `AIProvider` (+ фасад §20.1), **MockAIProvider**, AnthropicProvider (официальный Go SDK, usage → стоимость, классификация ошибок, circuit breaker, ретраи с backoff), Model Router (+escalation с причиной), ContextBuilder (ограниченный, redacted, манифест), prompt-шаблоны с версиями, AI Processing Queue, операции: анализ задачи, генерация ТЗ (как предложения по секциям), анализ расследования (как гипотезы), code review; `ai_suggestions` (принятие человеком); статус AI в Dashboard.
**Тесты:** все AI-тесты на Mock; `AI_DISABLED` → ноль сетевых вызовов (транспорт-ловушка); fallback при ошибках; prompt-injection фикстуры (данные с инструкциями не меняют поведение структуры результата); результаты помечены `ai_generated`/`is_test`; восстановление AI без дублирования заданий.
**Ручная проверка с реальным API** — только с разрешения OWNER (расходует бюджет).

---

### Phase 14 — AI Cost Management

**Задачи**: pricing (история цен), бюджетные периоды (Asia/Almaty), резервирование/settle (ARCHITECTURE §8), категории 35/10/5, пороги 50/70/80/90/100 % + уведомления, приоритеты P1–P3, per-user и per-project лимиты, исключения, отключение Opus/AI, экран AI Usage (графики по дням, история по месяцам, разрезы), Budget Management.
**Тесты (обязательные из §30):** тарифы input/output раздельно, смешанный расход, Sonnet и Opus расчёт, лимиты категорий, общий лимит $50, сброс 1-го числа (подмена часов, граница суток в Asia/Almaty), история прошлых месяцев сохраняется, блокировка при исчерпании, **параллельные запросы не превышают бюджет** (N горутин), повторное списание одной операции невозможно (idempotency), stale reservation.

---

### Phase 15 — Restricted Executor & DevOps

**Задачи**: реестр команд (allowlist + схемы параметров), запуск без shell, docker socket proxy (read-only), диагностика CPU/RAM/Disk/Docker/PG/Nginx/логи, предупреждения о диске, интеграция мутирующих команд с Approval Manager, аудит выполнения.
**Тесты:** инъекции в параметры отклоняются, неизвестная команда отклоняется, таймаут и лимит вывода, redaction вывода, мутирующая команда без approval невозможна, `is_corporate` сервер → deny.

---

### Phase 16 — Hardening

Security review (по SECURITY_DESIGN, чек-лист OWASP ASVS L2 выборочно), нагрузочные тесты основных эндпоинтов, проверка бэкапов и восстановления (restore на чистый инстанс), recovery-тесты (падение процесса во время сбора данных / AI-запроса / согласования), e2e Playwright по сценариям MVP, runbook (деплой, обновление, ротация секретов, восстановление), production readiness checklist.

---

## 3. Соответствие MVP Acceptance Criteria (§32)

| # | Критерий | Фаза |
|---|---|---|
| 1 | Запуск без AI API Key | 1 (тест), подтверждается в каждой фазе |
| 2–3 | User Management, RBAC | 2 |
| 4 | Ручное подключение проектов | 3 |
| 5 | Task Manager | 4 |
| 6 | Telegram Bot | 5 |
| 7 | Dashboard | 2–8 (инкрементально) / 8 |
| 8–11 | Requirements, ТЗ, уточнения, отправка заказчику | 6–7 |
| 12–15 | Утверждение версии, запрос изменений, неизменность, гейт READY | 7 |
| 16–21 | Расследование, MockConnector, события, Timeline, Evidence, Report | 9 |
| 22–23 | Change Manager, технический Approval | 11 |
| 24 | Permissions во всех чувствительных операциях | 2 + каждая фаза (матрица authz) |
| 25 | Fallback Mode | 5, 13 |
| 26 | Нет доступа к корпоративной инфраструктуре | 3 (denylist), 15 (executor) |
| 27–33 | AI через абстракцию, роутер, учёт стоимости, $50, разрезы, пороги, отключение | 13–14 |

**MVP без AI = Phases 1–11** (Phase 10 и 12 — желательно, но критерии §32 их не требуют: п.17 требует только MockConnector). Предлагаемый порядок после MVP: 12 → 13 → 14 → 15 → 16 **[OQ-31]**.

---

## 4. Ориентировочная оценка

Оценка в «сессиях разработки» (одна сессия ≈ один сфокусированный день работы с Claude Code и проверкой OWNER). Очень приблизительно, уточняется после Phase 1.

| Phase | Сессий |
|---|---:|
| 1 Foundation | 2–3 |
| 2 Users & RBAC | 3–4 |
| 3 Projects | 2 |
| 4 Tasks | 3 |
| 5 Telegram | 3 |
| 6 Requirements & Specs | 3–4 |
| 7 Customer Approval | 3 |
| 8 Dashboard | 3–5 |
| 9 Investigations | 4–5 |
| 10 Connectors | 3–4 (зависит от доступов) |
| 11 Changes & Approvals | 2–3 |
| 12 Intelligence | 3–4 |
| 13 AI | 3–4 |
| 14 AI Cost | 3 |
| 15 Executor & DevOps | 2–3 |
| 16 Hardening | 3–4 |

---

## 5. Ближайший шаг

После утверждения Phase 0 OWNER'ом и ответов на вопросы, блокирующие Phase 1–2 (см. OPEN_QUESTIONS, колонка «Блокирует»), — начать **Phase 1 — Foundation** с задачи `TASK-P1-001: Go initialization & project skeleton`.
