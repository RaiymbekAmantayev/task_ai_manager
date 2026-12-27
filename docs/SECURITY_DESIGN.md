# SECURITY DESIGN — Personal AI Development Manager

**Статус:** Phase 0 — Draft v0.1
**Связанные документы:** [ARCHITECTURE](ARCHITECTURE.md) · [DATABASE_DESIGN](DATABASE_DESIGN.md) · [RISK_REGISTER](RISK_REGISTER.md)

---

## 1. Модель угроз (кратко)

### 1.1. Активы

| Актив | Ценность |
|---|---|
| Учётные данные внешних систем (amoCRM OAuth, HH OAuth, git deploy keys) | Доступ к CRM и персональным данным соискателей/клиентов |
| Исходный код подключённых проектов | Интеллектуальная собственность |
| Данные расследований (evidence) | Персональные данные (контакты, резюме), коммерческие данные |
| Утверждённые ТЗ и evidence согласований | Юридически значимые договорённости с заказчиком |
| AI API key и бюджет | Деньги |
| Сессии пользователей, Telegram bot token | Доступ к платформе |
| VPS (через Executor / DevOps) | Инфраструктура |

### 1.2. Нарушители

| Нарушитель | Возможности |
|---|---|
| Внешний анонимный | Доступ к публичному HTTPS (login, review-страница), Telegram-боту |
| Приглашённый пользователь с низкими правами | Попытки эскалации прав, доступа к чужим проектам (IDOR) |
| Деактивированный пользователь | Старые сессии, старые Telegram-кнопки |
| Заказчик по review-ссылке | Пересылка/утечка ссылки |
| «Отравленные» данные | Код репозитория, логи, данные CRM, содержимое резюме — prompt injection в AI, XSS в Dashboard |
| Сам AI | Галлюцинации, попытка выполнить действие, утечка секретов в промпт |
| Компрометированная зависимость | Supply chain (npm/go modules) |

### 1.3. Основные угрозы (STRIDE) и меры

| Угроза | Мера (раздел) |
|---|---|
| S: подбор кода входа, кража сессии | §2 — rate limit, короткоживущие коды, HttpOnly/Secure/SameSite cookies |
| T: изменение утверждённого ТЗ / evidence / аудита | §5 — заморозка + хеш + триггеры + права роли БД |
| R: отрицание согласования заказчиком | §5.2 — evidence с хешем документа, IP/UA, append-only события |
| I: утечка секретов в логи/AI/UI | §6, §7 — шифрование, redaction, denylist файлов |
| I: IDOR между проектами | §3.4 — проверка project scope в сервисе + составные FK |
| D: исчерпание квот API / бюджета AI | §10 — rate limiting, budget enforcement, circuit breaker |
| E: эскалация прав, выполнение команд | §3, §9 — authz в каждом use case, allowlist executor, approvals |

---

## 2. Аутентификация

### 2.1. Invitation-only (§6.1)

- Первый OWNER создаётся CLI-командой на сервере: `server bootstrap-owner --telegram-id <id> --name "<name>"`. Команда отказывает, если активный OWNER уже существует. Доступ к CLI = доступ к серверу (доверенная граница).
- Остальные пользователи — только по приглашению (`can_manage_users`):
  - токен приглашения: 32 байта `crypto/rand`, base64url; в БД — SHA-256; показывается один раз;
  - бессрочный (решение OWNER), одноразовый, отзываемый;
  - опционально `intended_telegram_id` — принять может только указанный Telegram-аккаунт (рекомендуется);
  - принятие: deep-link в бота `t.me/<bot>?start=inv_<token>` → бот получает неподделываемый `from.id` → пользователь создаётся с этим `telegram_id`.
- Невозможно самостоятельно зарегистрироваться; неизвестный Telegram ID получает отказ, событие пишется в `access_audit_logs`.

### 2.2. Вход в Dashboard (по умолчанию, [OQ-3])

1. Пользователь вводит Telegram username или ID на странице входа.
2. Если пользователь существует и активен — бот отправляет 6-значный код (TTL 5 мин). Ответ страницы одинаковый в обоих случаях (нет перечисления пользователей).
3. Ввод кода: максимум 5 попыток на код, rate limit по IP и по пользователю (например, 5 запросов кода / 15 мин). Сравнение хешей в constant time.
4. Успех → серверная сессия.

Альтернатива (если выбрано в OQ-3): Telegram Login Widget (проверка HMAC-SHA256 подписи по bot token, `auth_date` ≤ 1 мин) или пароль (argon2id) + TOTP.

### 2.3. Сессии

- Токен 32 байта `crypto/rand`; в БД `user_sessions.token_hash` (SHA-256).
- Cookie: `__Host-pam_session`; `HttpOnly; Secure; SameSite=Strict; Path=/`; без `Domain`.
- Абсолютный TTL 7 дней, idle-timeout 24 ч (настраивается); ротация токена при входе (session fixation).
- Logout отзывает сессию; деактивация пользователя отзывает **все** его сессии в той же транзакции.
- При каждом запросе проверяется: сессия не отозвана и не истекла, пользователь `ACTIVE`.

### 2.4. CSRF

- `SameSite=Strict` + обязательный заголовок `X-CSRF-Token` для изменяющих запросов (double-submit: токен выдаётся `GET /api/v1/auth/me`, привязан к сессии). Проверка `Origin`/`Sec-Fetch-Site` для изменяющих запросов.

### 2.5. Telegram

- Пользователь идентифицируется **только** по `from.id` из апдейта (Bot API гарантирует его подлинность при long polling с секретным токеном бота). Username не используется для авторизации.
- `telegram_id` неизменяем после привязки (триггер БД) — §6.3.
- Каждая команда и каждый callback → полная проверка: пользователь существует, `ACTIVE`, есть право на действие в нужном проекте.
- `callback_data` содержит только непрозрачный ID записи `telegram_callbacks` (с `user_id`, `expires_at`, `used_at`) — нельзя подделать параметры, кнопку нельзя использовать другому пользователю или повторно (для одноразовых действий).
- Бот отвечает только в приватных чатах (группы — игнорировать, **[OQ-27]**).
- Bot token — только из env/секрета, никогда в логах (redaction паттерна `\d{8,10}:[A-Za-z0-9_-]{35}`).

### 2.6. Доступ заказчика по ссылке (CUSTOMER_LINK)

- Токен 32 байта, хранится хеш, TTL 14 дней (настраивается), привязан к `customer_approval_id` (= версия ТЗ + контакт).
- Страница даёт доступ **только** к одному документу и форме решения; никакого доступа к остальным API.
- Решение — одноразовое (после решения ссылка показывает только результат).
- Защита от пересылки ссылки **[OQ-5]**: по умолчанию — дополнительное подтверждение одноразовым кодом на email/Telegram контакта перед кнопкой решения (если у контакта есть email/Telegram); иначе — только ссылка, и это отражается в evidence как «уровень подтверждения: LINK_ONLY».
- `Referrer-Policy: no-referrer`, `X-Robots-Tag: noindex`, токен не попадает в логи Nginx (лог с маскировкой пути `/review/*`).

---

## 3. Авторизация (RBAC + granular permissions)

### 3.1. Модель

- **Роль** (`OWNER | ADMIN | DEVELOPER | REPORTER | VIEWER`) — категория пользователя и **шаблон** начальных прав.
- **Permission** (30 кодов §6.3) — фактическое право. Выдаётся явно: глобально (`user_permissions`) или на проект (`project_permissions`).
- «Роли и permissions независимы» (§6.3) трактуется так **[OQ-6]**: при приглашении/назначении в проект права копируются из шаблона роли, далее OWNER может их добавлять/убирать независимо от роли. Смена роли не меняет права автоматически (предлагается пересмотр).

### 3.2. Вычисление права

```text
allowed(actor, perm, scope) :=
     actor.status == ACTIVE
  && not hardDenied(actor, perm, scope)                 -- правила разделения обязанностей (§3.3)
  && ( actor.role == OWNER && perm not in OWNER_EXCLUDED
       || perm ∈ user_permissions(actor)                -- глобальное
       || scope.project != nil
          && member(actor, scope.project)                -- участник и не удалён
          && project.status allows perm                  -- ARCHIVED → только view-права
          && perm ∈ project_permissions(actor, scope.project) )
```

- OWNER имеет все права, **кроме** исключённых: `OWNER_EXCLUDED = {}` для обычных прав, но действует §3.3.
- ADMIN «не получает автоматически unrestricted server access» (§6.2): `can_manage_servers`, `can_execute_devops`, `can_execute_changes`, `can_manage_ai_budget` **отсутствуют** в шаблоне ADMIN и выдаются только OWNER'ом явно.
- Шаблоны (начальные, **[OQ-6]**):

| Permission | OWNER | ADMIN | DEVELOPER | REPORTER | VIEWER |
|---|:-:|:-:|:-:|:-:|:-:|
| can_view_project, can_view_tasks | ✔ | ✔ | ✔ | ✔ (свои задачи) | ✔ |
| can_create_tasks | ✔ | ✔ | ✔ | ✔ (BUG/FEATURE/GENERAL) | |
| can_edit_tasks, can_assign_tasks | ✔ | ✔ | ✔ | | |
| can_delete_tasks | ✔ | ✔ | | | |
| can_use_ai, can_generate_specs | ✔ | ✔ | ✔ | | |
| can_view_ai_usage | ✔ | ✔ | | | |
| can_view_repository, can_view_code | ✔ | ✔ | ✔ | | |
| can_request_code_changes | ✔ | ✔ | ✔ | | |
| can_prepare_changes | ✔ | | ✔ | | |
| can_create_investigation, can_view_investigation | ✔ | ✔ | ✔ | | |
| can_manage_integrations | ✔ | | | | |
| can_submit_customer_approval | ✔ | ✔ | | | |
| can_approve_customer_specification | только если является контактом заказчика (§3.3) | | | | |
| can_approve_changes | ✔ | ✔ | | | |
| can_execute_changes | ✔ | | | | |
| can_manage_users | ✔ | ✔ (кроме OWNER/ADMIN) | | | |
| can_manage_projects | ✔ | ✔ | | | |
| can_manage_ai_budget, can_manage_servers, can_execute_devops | ✔ | | | | |

- REPORTER: «просмотр собственных задач» — scope-фильтр `creator_id = actor` поверх `can_view_tasks`.

### 3.3. Разделение обязанностей (жёсткие запреты)

| Правило | Источник |
|---|---|
| Решение по Customer Approval принимает только контакт заказчика с правом утверждения для этого проекта. Право `can_approve_customer_specification` без связи «пользователь ↔ customer_contact ↔ approval right» не позволяет утверждать. OWNER не может утвердить за заказчика. | §13.4 |
| Внутренний review ТЗ (`spec_reviews`) не может изменить статус Customer Approval. | §13.4 |
| Approver технического действия HIGH/CRITICAL ≠ инициатор. | §16 |
| Повышение общего AI-лимита выше $50 — только OWNER, двухшаговое подтверждение (ввод суммы + повторное подтверждение), аудит. | §22.11 |
| AI-актор не обладает правами `can_approve_*`, `can_execute_*`, `can_manage_*`. | §15, §24 |
| Изменение Execution Policy — только OWNER. | §6.2 |
| ADMIN не может назначать/снимать OWNER и других ADMIN, не может выдавать права, которых нет у него самого. | — |

### 3.4. Где проверяется

- **Сервисный слой — обязательная точка** (`authz.Require` в каждом use case). HTTP-middleware выполняет только аутентификацию и CSRF. Telegram-обработчики и воркеры вызывают те же сервисы → одинаковые проверки (§6.3, §28).
- Списки: запросы всегда содержат фильтр `project_id IN (<доступные актору проекты>)` — нельзя получить чужие данные даже при ошибке в хендлере.
- Объекты по ID: загрузка → проверка `project_id` объекта ∈ доступные → иначе `404` (не раскрывать существование) и запись в `access_audit_logs`.
- Тесты: матрица «роль × permission × endpoint» генерируется из реестра эндпоинтов; тест падает, если новый эндпоинт не объявил требуемое право.

---

## 4. Изоляция проектов (§2.3)

- `project_id` во всех проектных таблицах, составные FK против межпроектных ссылок (DATABASE_DESIGN §1.1).
- Репозитории клонируются в `repos/<project_id>/<repo_id>`; сканер не выходит за пределы каталога (проверка `filepath.Rel`, запрет symlink-выходов).
- Внешние подключения принадлежат проекту; использовать в расследовании другого проекта нельзя.
- AI-контекст собирается только из данных одного проекта; cross-project — только по явному запросу OWNER с правами на оба проекта (§2.3), с аудитом.
- AI-бюджеты и отчёты — по проектам.

---

## 5. Целостность и неизменяемость

### 5.1. Canonical JSON и хеши

- Canonical form: JSON с отсортированными ключами, без лишних пробелов, UTF-8 NFC, числа в каноническом виде (RFC 8785 JCS).
- `SHA-256` для: версии ТЗ (`content_hash`), payload технического approval (`payload_hash`), evidence (`sha256`), отчётов расследований, цепочки аудита.

### 5.2. Customer Approval evidence (§13.3)

Сохраняется: specification ID, version ID, customer ID, contact (approver) ID, статус, timestamp (UTC), **хеш документа**, комментарии и замечания, канал, IP/UA (для ссылки), уровень подтверждения личности, ссылка на `audit_logs`. В интерфейсе заказчику показывается хеш (первые 12 символов) — тот же хеш попадает в evidence.

### 5.3. Защита от изменения

| Объект | Защита |
|---|---|
| Замороженные версии ТЗ и их секции | Триггер БД + проверки сервиса |
| Решения Customer Approval | Условный UPDATE (PENDING → решение) + триггер «после решения неизменяемо» |
| Evidence, события timeline, события согласований, история задач, аудит | `forbid_update_delete()` + роль `pam_app` без UPDATE/DELETE |
| Payload технического approval | Триггер; изменение → новый approval |
| Audit log | + hash chain, периодическая проверка |

---

## 6. Секреты

### 6.1. Хранение

- Секреты приложения (DB password, bot token, encryption key, AI key) — в env, файл `.env` на сервере с правами `600`, вне репозитория; в Docker — через `env_file`/docker secrets. В репозитории только `.env.example`.
- Секреты интеграций (OAuth tokens amoCRM/HH, git deploy keys, токены) — в таблице `secrets`, шифрование **AES-256-GCM**, ключ `APP_ENCRYPTION_KEY` (32 байта), `key_id` для ротации, уникальный nonce на запись, AAD = `owner_kind|owner_id` (нельзя переставить шифротекст на другую запись).
- API никогда не возвращает значения секретов (только «задан / не задан / последнее обновление»).
- OAuth refresh — в коннекторе, новые токены сразу шифруются; при ошибке refresh → статус подключения `NEEDS_REAUTH` + уведомление OWNER.

### 6.2. Ротация

- Ротация ключа шифрования: новый `key_id` → фоновая перешифровка → удаление старого ключа из env.
- Bot token / AI key: замена env + перезапуск; рекомендуемая периодичность и процедура — в runbook (Phase 16).

---

## 7. Redaction (единый пакет `platform/redact`)

Применяется: логи приложения, сохранение evidence, сниппеты кода сканера, AI-контекст, Telegram-сообщения, ошибки, возвращаемые в API.

- **По ключам** (регистронезависимо, в JSON/формах/заголовках): `password, passwd, secret, token, access_token, refresh_token, api_key, apikey, authorization, cookie, set-cookie, private_key, client_secret, session`.
- **По паттернам**: приватные ключи (`-----BEGIN .*PRIVATE KEY-----`), AWS (`AKIA[0-9A-Z]{16}`), Anthropic (`sk-ant-[A-Za-z0-9_-]+`), общий `sk-[A-Za-z0-9]{20,}`, GitHub (`gh[pousr]_[A-Za-z0-9]{36,}`), GitLab (`glpat-[A-Za-z0-9_-]{20,}`), Slack (`xox[baprs]-...`), Telegram bot token, JWT (`eyJ[\w-]+\.[\w-]+\.[\w-]+`), URL с учётными данными (`scheme://user:pass@`), DSN с `password=`.
- **Файлы, которые не читаются вообще**: `.env`, `.env.*` (кроме `.env.example` — читается с redaction значений), `*.pem`, `*.key`, `*.p12`, `*.pfx`, `id_rsa*`, `id_ed25519*`, `*.kdbx`, `credentials*.json`, `service-account*.json`, `secrets.*`, `*.tfstate`, `.npmrc`, `.pypirc`, `.netrc`, `.git-credentials`, `.docker/config.json`.
- Redaction заменяет значение на `[REDACTED:<kind>]` и записывает факт маскировки (без значения) в `redactions`.
- Персональные данные из CRM/HH в evidence сохраняются (нужны для расследования), но **в AI не передаются по умолчанию**: телефоны/email/ФИО маскируются в AI-контексте, если OWNER не разрешил иное на уровне проекта **[OQ-28]**.

---

## 8. Безопасность AI-слоя (§29)

1. **Нет инструментов исполнения.** В MVP AI не вызывает tools/функции, способные что-то изменить; ответ — текст/структурированный JSON. Любое действие на основе ответа — через человека (`ai_suggestions`) и, для технических действий, через Approval Manager.
2. **Недоверенные данные** (код, логи, CRM, резюме, комментарии заказчика) передаются в отдельных разграниченных блоках (`<untrusted_data source="...">...</untrusted_data>`); системный промпт явно указывает, что инструкции внутри данных не выполняются. Экранирование закрывающих тегов в данных.
3. **Structured output**: где возможно — JSON Schema; ответ валидируется строго; невалидный → ошибка операции, не «частичное применение».
4. **Контекст ограничен и проверяем** (§23.1): ContextBuilder сохраняет манифест (какие файлы/записи вошли, их хеши) в `ai_runs`; секреты исключаются §7.
5. **Маркировка**: все AI-результаты `ai_generated=true`, Mock — `is_test=true`; в UI отличимы.
6. **AI не может** менять статусы согласований, утверждать, выполнять изменения, тратить бюджет сверх лимита (enforced в Budget, не в промпте).
7. Факт vs гипотеза: AI-выводы в расследованиях создаются как `HYPOTHESIS`; перевод в `FACT`/`ROOT_CAUSE_CONFIRMED` — только человеком с привязкой evidence (§14.11).
8. Если ответ модели содержит признаки prompt-injection (просьба вывести секреты, выполнить команды) — флаг `suspicious_output` и пометка в UI.

---

## 9. Restricted Executor и DevOps (§18, §19)

- Нет shell: команды запускаются `exec.CommandContext(ctx, binary, fixedArgs...)` из реестра; параметры валидируются по схеме (enum, regex для имени контейнера `^[a-zA-Z0-9_.-]{1,64}$`), никогда не конкатенируются в строку.
- Реестр (MVP, read-only): `docker.ps`, `docker.stats`, `docker.logs(container, tail≤500)`, `docker.inspect.health(container)`, `nginx.config_test`, `pg.health`, `host.disk_usage`, `host.memory`, `host.cpu_load`. Мутирующие команды (`docker.restart`) — только Phase 15 и через approval.
- Процесс app работает от непривилегированного пользователя (uid 10001), read-only root FS, `no-new-privileges`, cap_drop ALL.
- Docker: доступ только через read-only docker socket proxy (разрешены `GET /containers/json`, `/containers/{id}/json`, `/containers/{id}/logs`, `/containers/{id}/stats`, `/info`, `/version`; запрещены POST/DELETE, exec, build, volumes) — RISK R-07.
- Нет SSH, нет изменения firewall, нет чтения `.env`, нет корпоративных серверов (`servers.is_corporate=true` → deny).
- Деструктивные миграции БД — отдельный approval с `risk_level=CRITICAL` и независимым approver.
- Таймаут на команду (по умолчанию 15 с), лимит вывода (256 KiB), redaction вывода, запись в `tool_executions`.

---

## 10. Защита от злоупотреблений и отказов

| Механизм | Где |
|---|---|
| Rate limiting (token bucket в памяти, по IP и по пользователю) | login/code, review-страница, API в целом (напр. 20 rps/пользователь), Telegram-команды (напр. 30/мин/пользователь) |
| Ограничение размера запроса | 1 MiB JSON по умолчанию, загрузки файлов — 20 MiB (настраивается) |
| Таймауты HTTP | `ReadHeaderTimeout 5s`, `ReadTimeout 30s`, `WriteTimeout 60s`, `IdleTimeout 120s` |
| Квоты внешних API | token bucket на подключение + `api_quota_usage`; ретраи только на 429/5xx с backoff, уважение `Retry-After` |
| AI budget | резервирование до запроса (ARCHITECTURE §8), никаких бесконечных ретраев при исчерпании |
| Circuit breaker AI | после N подряд ошибок класса OVERLOADED/NETWORK → OPEN на T, затем HALF_OPEN |
| Graceful shutdown | SIGTERM → прекратить приём, дождаться запросов/джобов (≤ 30 с), освободить lease, закрыть пул |

---

## 11. Валидация ввода и выходных данных

- Строгий JSON-декодинг (`DisallowUnknownFields`), валидация полей (длины, enum, UUID, диапазоны дат).
- SQL — только параметризованные запросы (sqlc/pgx); динамическая сортировка — по allowlist колонок.
- Markdown (описания задач, ТЗ, комментарии) рендерится на frontend через санитайзер (DOMPurify), без `dangerouslySetInnerHTML` с сырым HTML.
- Данные из внешних систем и репозиториев отображаются как текст (экранирование по умолчанию React).
- Загрузки: проверка MIME по содержимому, запрет исполнения, хранение вне web-root, отдача с `Content-Disposition: attachment` и `X-Content-Type-Options: nosniff`.

---

## 12. Транспорт и HTTP-заголовки

- HTTPS only (Let's Encrypt через certbot/acme в контейнере nginx), HTTP → 301. TLS 1.2+ (предпочтительно 1.3).
- Заголовки: `Strict-Transport-Security: max-age=31536000; includeSubDomains`, `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'`, `X-Content-Type-Options: nosniff`, `Referrer-Policy: same-origin` (для `/review/*` — `no-referrer`), `Permissions-Policy: camera=(), microphone=(), geolocation=()`.
- PostgreSQL не публикуется наружу; доступ к БД — только из docker-сети.
- Исходящие запросы коннекторов — TLS с проверкой сертификатов; запрет запросов на приватные адреса (SSRF-защита для настраиваемых `base_url`: проверка схемы `https`, домены по allowlist провайдера, напр. `*.amocrm.ru`, `*.kommo.com`, `api.hh.ru`).

---

## 13. Аудит

Логируются в `audit_logs` (§34.9): вход/выход, приглашения, изменение ролей/прав, деактивация, создание/архивация проектов, изменение execution policy, все переходы задач (дублируется в `task_events`), заморозка/отправка/решение по ТЗ, создание/закрытие расследований, сбор данных (какие API-запросы, без секретов), технические approvals и выполнение команд, изменения бюджета/цен/маршрутизации AI, изменение секретов (факт, не значение).

Отказы доступа — в `access_audit_logs` (§6.3).

---

## 14. Supply chain и разработка

- Go: `go.sum`, `govulncheck` в CI; минимум зависимостей.
- npm: lock-файл, `npm audit --omit=dev` в CI, без postinstall-скриптов от непроверенных пакетов где возможно.
- Docker-образы: pinned digests, distroless/static для app, non-root.
- `gosec` + `staticcheck` + `golangci-lint` в CI.
- Секреты в репозитории: pre-commit / CI сканер (gitleaks).

---

## 15. Персональные данные

Платформа обрабатывает персональные данные (контакты заказчиков, данные CRM, резюме HH). Требуется решение OWNER о правовых основаниях и сроках хранения **[OQ-28]** (законодательство РК о персональных данных). Технически предусмотрено: шифрование секретов, ограничение доступа по проектам, маскирование ПДн в AI-контексте, возможность удаления evidence расследования целиком по решению OWNER (с записью в аудит — исключение из правила append-only, отдельная процедура).
