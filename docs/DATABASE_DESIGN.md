# DATABASE DESIGN — Personal AI Development Manager

**Статус:** Phase 0 — Draft v0.1
**СУБД:** PostgreSQL 18 (минимум 16)
**Связанные документы:** [ARCHITECTURE](ARCHITECTURE.md) · [SECURITY_DESIGN](SECURITY_DESIGN.md)

---

## 1. Общие соглашения

| Тема | Решение |
|---|---|
| Первичные ключи | `id uuid` UUIDv7 (генерируется в Go, сортируется по времени). |
| Человеко-читаемые ключи | `projects.key` (напр. `ATT`), `tasks.number` в рамках проекта → `ATT-42`; `changes.number` → `CHG-000045`; `investigations.number` → `INV-000012`. Генерация через счётчики `project_counters` / sequences в той же транзакции. |
| Время | Только `timestamptz` (хранится UTC). `created_at DEFAULT now()`, `updated_at` обновляется триггером `set_updated_at()`. |
| Статусы/типы | `text` + `CHECK (status IN (...))` вместо PG ENUM — проще миграции (добавление значения без `ALTER TYPE`). |
| Деньги | `BIGINT` микро-доллары (`*_micro_usd`), 1 USD = 1 000 000. `currency text DEFAULT 'USD'`. |
| Цены моделей | `BIGINT` микро-доллары за 1M токенов (`$3 / 1M` → `3000000`). |
| JSON | `jsonb` для расширяемых/внешних данных (сырые события, settings, payload). Структурные бизнес-поля — отдельными колонками. |
| Soft delete | Не используется для бизнес-сущностей с историей; вместо этого статусы `ARCHIVED`/`CANCELLED`/`DEACTIVATED`. Жёсткое удаление — только для истёкших технических данных (сессии, idempotency keys). |
| Optimistic locking | `version int NOT NULL DEFAULT 1` у редактируемых сущностей (tasks, requirements, feature_specs, project_settings). UPDATE `... WHERE id=$1 AND version=$2`. |
| Изоляция проектов | Все проектные таблицы содержат `project_id uuid NOT NULL REFERENCES projects(id)`; дочерние таблицы — составной FK `(project_id, parent_id)` там, где важно не допустить связывания объектов из разных проектов (см. §1.1). |
| Неизменяемость | Триггеры `forbid_update_delete()` на append-only таблицах; триггер заморозки `spec_versions`/`specification_sections`. |
| Именование | snake_case, таблицы во множественном числе, FK — `<entity>_id`, индексы `ix_<table>_<cols>`, уникальные `ux_<table>_<cols>`. |
| Миграции | goose, файлы `migrations/NNNN_<name>.sql`, только вперёд в production; каждая миграция обратима в dev (`-- +goose Down`). Деструктивные миграции — отдельный approval (§18). |

### 1.1. Защита от межпроектного связывания

Пример: задача не должна ссылаться на ТЗ другого проекта.

```sql
ALTER TABLE feature_specs ADD CONSTRAINT ux_feature_specs_project_id UNIQUE (project_id, id);
ALTER TABLE tasks
  ADD CONSTRAINT fk_tasks_spec_same_project
  FOREIGN KEY (project_id, specification_id) REFERENCES feature_specs (project_id, id);
```

Тот же приём — для `tasks.investigation_id`, `tasks.parent_task_id`, `task_dependencies`, `changes.task_id`, `investigation_related_tasks`, `customer_requests.customer_id` (через `project_customers`).

---

## 2. Users & Access

### users
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| telegram_id | bigint UNIQUE NULL | неизменяемый внешний ID (§6.3); после установки менять нельзя — триггер |
| telegram_username | text NULL | информативно, может меняться |
| display_name | text NOT NULL | |
| email | citext UNIQUE NULL | опционально |
| role | text NOT NULL CHECK IN (OWNER, ADMIN, DEVELOPER, REPORTER, VIEWER) | |
| status | text NOT NULL CHECK IN (ACTIVE, DEACTIVATED) | |
| timezone | text NOT NULL DEFAULT 'Asia/Almaty' | |
| deactivated_at, deactivated_by | timestamptz, uuid | |
| created_at, updated_at | | |

- `ux_users_single_owner`: `CREATE UNIQUE INDEX ... ON users ((true)) WHERE role='OWNER' AND status='ACTIVE'` — ровно один активный OWNER **[OQ-6]**.

### permissions (справочник)
`code text PK` (`can_view_project`, …, `can_execute_devops` — 30 кодов из §6.3), `scope_kind text CHECK IN (GLOBAL, PROJECT, BOTH)`, `description`.

### role_permission_templates
`role text, permission_code text FK, PK(role, permission_code)` — шаблон прав, который **копируется** в `user_permissions`/`project_permissions` при приглашении. Роль не выдаёт права динамически (§6.3 «роли и permissions независимы») **[OQ-6]**.

### user_permissions (глобальные)
`user_id FK, permission_code FK, granted_by, granted_at, PK(user_id, permission_code)`.

### project_members
`project_id FK, user_id FK, project_role text CHECK IN (ADMIN, DEVELOPER, REPORTER, VIEWER), added_by, added_at, removed_at NULL, PK(project_id, user_id)`.

### project_permissions
`project_id, user_id, permission_code, granted_by, granted_at, PK(project_id, user_id, permission_code)`, FK `(project_id, user_id) → project_members`.

### user_invitations
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| token_hash | bytea UNIQUE NOT NULL | SHA-256 токена; сам токен показывается один раз |
| role | text NOT NULL | |
| intended_telegram_id | bigint NULL | если указан — принять может только этот Telegram ID |
| project_grants | jsonb NOT NULL DEFAULT '[]' | `[{project_id, project_role, permissions[]}]` |
| global_permissions | text[] NOT NULL DEFAULT '{}' | |
| created_by | uuid FK | |
| expires_at | timestamptz NULL | NULL = бессрочно (по умолчанию) |
| redeemed_at, redeemed_by | timestamptz, uuid NULL | одноразовое |
| revoked_at | timestamptz NULL | |

### user_sessions
`id uuid PK, user_id FK, token_hash bytea UNIQUE, channel text (WEB), created_at, last_seen_at, expires_at, revoked_at NULL, ip inet, user_agent text`. Индекс `ix_user_sessions_user_id`. При деактивации пользователя — `UPDATE ... SET revoked_at=now() WHERE user_id=$1`.

### login_codes
`id, user_id FK, code_hash bytea, expires_at, attempts int, consumed_at NULL, requested_ip inet` — одноразовые коды входа через Telegram **[OQ-3]**.

### access_audit_logs (append-only)
`id, occurred_at, actor_user_id NULL, telegram_id NULL, channel, action text, permission_code NULL, project_id NULL, resource_type, resource_id, result text CHECK IN (DENIED, UNAUTHENTICATED, RATE_LIMITED), ip inet, user_agent, request_id`. Индексы по `occurred_at`, `actor_user_id`.

---

## 3. Projects

### projects
`id, key text UNIQUE (A-Z0-9, 2–10), name, description, status CHECK IN (ACTIVE, ARCHIVED), tech_stack text[], environment text CHECK IN (DEV, STAGING, PRODUCTION, MIXED), created_by, created_at, updated_at, archived_at`.

### project_settings
`project_id PK FK, default_execution_policy text DEFAULT 'SELF_SERVICE', spec_required_task_types text[] DEFAULT '{BUG,FEATURE,IMPROVEMENT}', ai_enabled bool DEFAULT false, settings jsonb, version, updated_by, updated_at`.

### project_execution_policies
`project_id, action_type text, policy text CHECK IN (SELF_SERVICE, AI_PREPARE, AI_EXECUTE, BLOCKED), updated_by, updated_at, PK(project_id, action_type)`. Отсутствие строки → `default_execution_policy`.

### project_counters
`project_id PK, next_task_number int` — `UPDATE ... RETURNING` для номеров задач.

### servers
`id, project_id NULL, name, host, environment, kind CHECK IN (PERSONAL_VPS, OTHER), is_corporate bool DEFAULT false, notes, created_by` — реестр (информационно). `is_corporate=true` → любые executor-действия запрещены (§18).

### repositories
`id, project_id FK, provider text (GITHUB, GITLAB, BITBUCKET, GENERIC_GIT) [OQ-14], url, default_branch, credential_id FK NULL → secrets, local_path, status (CONNECTED, ERROR, DISABLED), last_fetched_at, last_scanned_sha, created_by, created_at`. `UNIQUE (project_id, url)`.

### secrets (зашифрованные учётные данные)
`id, owner_kind (REPOSITORY, EXTERNAL_CONNECTION, AI_PROVIDER), name, ciphertext bytea, nonce bytea, key_id text, created_by, created_at, rotated_at`. Значение никогда не возвращается через API. См. SECURITY_DESIGN §6.

### repository_scans
`id, repository_id FK, project_id, commit_sha, base_sha NULL (для incremental), mode (FULL, INCREMENTAL), status (QUEUED, RUNNING, SUCCEEDED, PARTIAL, FAILED), started_at, finished_at, stats jsonb, errors jsonb`.

### scanned_files
`id, scan_id FK, repository_id, path, language, size_bytes, sha (git blob sha), category (SOURCE, CONFIG, MIGRATION, SCHEMA, DOC, TEST, MANIFEST, EXCLUDED_SECRET), excluded_reason NULL`. `UNIQUE(repository_id, path)` для актуального среза (обновляется при incremental) + история через scan_id **[уточнить в Phase 12]**.

### code_symbols
`id, repository_id, file_id FK, kind (FUNCTION, METHOD, TYPE, ROUTE, MODEL, MIGRATION, JOB, CONTROLLER, SERVICE, INTEGRATION), name, signature, line_start, line_end, metadata jsonb, commit_sha`. Индекс `(repository_id, kind)`, trigram-индекс по `name`.

### code_references
`id, repository_id, from_symbol_id, to_symbol_id NULL, to_name, kind (CALL, IMPORT, ROUTE_HANDLER, FK)`.

### project_documents
`id, project_id, title, source (REPOSITORY, UPLOAD, MANUAL), path NULL, content text, content_sha, created_at`.

### project_knowledge
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| project_id | uuid FK NOT NULL | |
| knowledge_type | text CHECK IN (ARCHITECTURE, BUSINESS_RULES, DATABASE, API, INTEGRATIONS, DEPLOYMENT, TECHNICAL_DECISIONS, KNOWN_ISSUES, TECHNICAL_DEBT, SPECIFICATIONS, INCIDENT_HISTORY, CHANGE_HISTORY) | §9 |
| title | text | |
| content | text | |
| source_type, source_ref | text | ссылка на файл/ТЗ/расследование/изменение |
| source_version | text | commit sha / spec version / ... |
| confidence | text CHECK IN (HIGH, MEDIUM, LOW) | |
| verification_status | text CHECK IN (UNVERIFIED, VERIFIED, OUTDATED) | |
| ai_generated | bool DEFAULT false | |
| search | tsvector GENERATED ALWAYS AS (setweight(to_tsvector('russian', coalesce(title,'')),'A') ‖ setweight(to_tsvector('russian', content),'B') ‖ to_tsvector('english', content)) STORED | §9 FTS |
| created_at, updated_at | | |

`CREATE INDEX ix_project_knowledge_search ON project_knowledge USING gin(search);`

---

## 4. Requirements & Customers

### customers
`id, name, kind (COMPANY, PERSON), notes, status (ACTIVE, ARCHIVED), created_by, created_at`.

### project_customers
`project_id, customer_id, PK(project_id, customer_id)` — заказчик доступен только в связанных проектах (изоляция).

### customer_contacts
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| customer_id | uuid FK | |
| full_name | text | |
| position | text NULL | |
| email | citext NULL | |
| phone | text NULL | |
| telegram_id | bigint NULL | для канала TELEGRAM |
| user_id | uuid NULL FK users | если контакт — пользователь платформы |
| status | ACTIVE / INACTIVE | |

### customer_contact_approval_rights
`contact_id, project_id, granted_by, granted_at, revoked_at NULL, PK(contact_id, project_id)` — кто уполномочен утверждать ТЗ этого проекта от имени заказчика (§13.2 п.3).

### customer_requests
`id, project_id, customer_id, contact_id NULL, request_type (BUG, FEATURE, IMPROVEMENT, GENERAL), title, description, expected_result NULL, actual_result NULL, business_priority NULL (LOW, MEDIUM, HIGH, CRITICAL), source_channel (WEB, TELEGRAM, EMAIL, MANUAL), related_objects jsonb, status (NEW, ANALYZING, CLARIFICATION, CONVERTED, DUPLICATE, REJECTED), duplicate_of NULL, idempotency_key, created_by, created_at`. Неизвестные поля — NULL (§11.2). `UNIQUE(project_id, idempotency_key)`. FTS-колонка `search` для поиска дубликатов.

### requirements
`id, project_id, request_id FK, code text (REQ-1…), statement text, kind (FUNCTIONAL, NON_FUNCTIONAL, BUSINESS_RULE, CONSTRAINT), status (DRAFT, NEEDS_CLARIFICATION, CONFIRMED, CONFLICT, OBSOLETE), assumption bool DEFAULT false, confirmed_by_customer bool DEFAULT false, conflicts_with uuid[] , version, created_at, updated_at`.

### requirement_history (append-only)
`id, requirement_id, version, statement, status, changed_by, changed_at, reason`.

### requirement_clarifications
`id, project_id, request_id, requirement_id NULL, question text, asked_by, asked_via, addressed_to_contact_id NULL, status (OPEN, ANSWERED, CANCELLED), created_at`.

### requirement_answers (append-only)
`id, clarification_id FK, answer text, answered_by_user_id NULL, answered_by_contact_id NULL, channel, answered_at, attachments jsonb`.

---

## 5. Specifications & Customer Approval

### feature_specs
`id, project_id, number (SPEC-n в проекте), title, spec_type (BUG, FEATURE, IMPROVEMENT, GENERAL, POST_INCIDENT), request_id NULL, task_id NULL, current_version_id NULL, approved_version_id NULL, status (= статус текущей версии, денормализация для списков), created_by, created_at, updated_at, version`. `UNIQUE(project_id, id)`.

### spec_versions
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| spec_id | uuid FK | |
| project_id | uuid | |
| version_number | int | `UNIQUE(spec_id, version_number)` |
| status | text CHECK IN (DRAFT, ANALYSIS, CLARIFICATION, INTERNAL_REVIEW, PENDING_CUSTOMER_APPROVAL, CHANGES_REQUESTED, APPROVED, REJECTED, SUPERSEDED) | §13.1 |
| based_on_version_id | uuid NULL | откуда скопирована |
| change_summary | text NULL | что изменилось относительно предыдущей |
| frozen_at | timestamptz NULL | момент заморозки |
| content_hash | bytea NULL | SHA-256 canonical JSON; NOT NULL если frozen |
| canonical_content | jsonb NULL | замороженный снимок, по которому считан хеш |
| created_by, created_at | | |

Ограничения:
- `CHECK (frozen_at IS NULL OR content_hash IS NOT NULL)`.
- `CREATE UNIQUE INDEX ux_spec_versions_one_approved ON spec_versions(spec_id) WHERE status='APPROVED'` — не более одной действующей утверждённой версии.
- `CREATE UNIQUE INDEX ux_spec_versions_one_open ON spec_versions(spec_id) WHERE status IN ('DRAFT','ANALYSIS','CLARIFICATION','INTERNAL_REVIEW','PENDING_CUSTOMER_APPROVAL')` — одна рабочая версия одновременно.

Триггер заморозки:

```sql
CREATE FUNCTION spec_versions_guard() RETURNS trigger AS $$
BEGIN
  IF OLD.frozen_at IS NOT NULL THEN
    -- разрешено только изменение статуса по допустимым переходам; содержимое и хеш — нет
    IF NEW.canonical_content IS DISTINCT FROM OLD.canonical_content
       OR NEW.content_hash   IS DISTINCT FROM OLD.content_hash
       OR NEW.version_number IS DISTINCT FROM OLD.version_number THEN
      RAISE EXCEPTION 'spec version % is frozen', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF OLD.status = 'APPROVED' AND NEW.status NOT IN ('APPROVED','SUPERSEDED') THEN
      RAISE EXCEPTION 'approved spec version % is immutable', OLD.id;
    END IF;
    IF OLD.status IN ('REJECTED','SUPERSEDED') AND NEW.status <> OLD.status THEN
      RAISE EXCEPTION 'terminal spec version % cannot change status', OLD.id;
    END IF;
  END IF;
  RETURN NEW;
END $$ LANGUAGE plpgsql;
-- + BEFORE DELETE: запрет удаления frozen версий
```

### specification_sections
`id, spec_version_id FK, section_key text (TITLE, GOAL, BUSINESS_PROBLEM, … OPEN_QUESTIONS, REPRODUCTION_STEPS, ACTUAL_BEHAVIOR, CONDITIONS, AFFECTED_USERS, FREQUENCY, ROOT_CAUSE), position int, content text (Markdown), source_refs jsonb, ai_generated bool, updated_by, updated_at`. `UNIQUE(spec_version_id, section_key)`. Триггер: UPDATE/INSERT/DELETE запрещены, если версия `frozen_at IS NOT NULL`.

### clarification_requests / clarification_answers
Уточнения в контексте конкретной версии ТЗ (§12.3): `clarification_requests(id, spec_version_id, question, status, asked_by, addressed_to_contact_id, created_at)`; `clarification_answers(id, clarification_request_id, answer, answered_by_user_id, answered_by_contact_id, channel, answered_at)` — append-only. (Уточнения на этапе требований — `requirement_clarifications`; оба вида показываются в единой истории.)

### spec_reviews (внутренняя проверка)
`id, spec_version_id, reviewer_id, decision (APPROVED_INTERNALLY, CHANGES_NEEDED), comments, created_at` — не является Customer Approval (§13.4).

### customer_approvals
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| project_id | uuid | |
| spec_id | uuid FK | |
| spec_version_id | uuid FK | |
| customer_id | uuid FK | |
| contact_id | uuid FK | кому отправлено / кто вправе решать |
| channel | text CHECK IN (CUSTOMER_LINK, TELEGRAM, DASHBOARD_USER, RECORDED_EXTERNAL) | |
| document_hash | bytea NOT NULL | = spec_versions.content_hash на момент отправки |
| review_token_hash | bytea NULL UNIQUE | для CUSTOMER_LINK |
| token_expires_at | timestamptz NULL | |
| status | text CHECK IN (PENDING, APPROVED, CHANGES_REQUESTED, REJECTED, EXPIRED, CANCELLED, SUPERSEDED) | |
| submitted_by | uuid FK users | can_submit_customer_approval |
| submitted_at | timestamptz | |
| decided_at | timestamptz NULL | |
| approver_contact_id | uuid NULL | фактически решивший контакт (= contact_id) |
| approver_user_id | uuid NULL | если решение через аккаунт |
| decision_comment | text NULL | |
| customer_remarks | jsonb NULL | структурированные замечания по секциям |
| decision_ip | inet NULL, decision_user_agent text NULL | |
| external_evidence_id | uuid NULL FK evidence | для RECORDED_EXTERNAL — обязательно |
| audit_log_id | uuid NULL | ссылка на запись audit_logs (§13.3 Audit reference) |

- `CHECK (channel <> 'RECORDED_EXTERNAL' OR external_evidence_id IS NOT NULL OR status='PENDING')`.
- `CREATE UNIQUE INDEX ux_customer_approvals_pending ON customer_approvals(spec_version_id, contact_id) WHERE status='PENDING'`.
- Решение фиксируется условным UPDATE `WHERE id=$1 AND status='PENDING' AND document_hash = (SELECT content_hash FROM spec_versions WHERE id=$2)`; после записи строка неизменяема (триггер).

### customer_approval_events (append-only)
`id, customer_approval_id, event_type (SUBMITTED, NOTIFIED, VIEWED, APPROVED, CHANGES_REQUESTED, REJECTED, EXPIRED, CANCELLED, REMINDER_SENT), actor_kind (USER, CONTACT, SYSTEM), actor_id, channel, occurred_at, ip, user_agent, details jsonb`.

---

## 6. Tasks

### tasks
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| project_id | uuid FK | |
| number | int | `UNIQUE(project_id, number)` → `ATT-42` |
| title | text NOT NULL | |
| description | text | |
| type | text CHECK IN (BUG, FEATURE, IMPROVEMENT, TECHNICAL_DEBT, REFACTOR, DEVOPS, INVESTIGATION, DOCUMENTATION, MAINTENANCE) | §10.1 |
| priority | text CHECK IN (P1, P2, P3, P4) **[OQ-24]** | |
| status | text CHECK IN (PENDING, BACKLOG, READY, IN_PROGRESS, WAITING_FOR_USER, AI_REVIEW, HUMAN_REVIEW, BLOCKED, DONE, CANCELLED) | §10.2 |
| status_before_block | text NULL | для возврата из BLOCKED |
| creator_id | uuid FK | |
| assignee_id | uuid NULL FK | должен быть членом проекта (проверка в сервисе) |
| execution_mode | text CHECK IN (SELF_SERVICE, AI_PREPARE, AI_EXECUTE, BLOCKED) | |
| parent_task_id | uuid NULL | составной FK same project |
| specification_id | uuid NULL | составной FK same project |
| investigation_id | uuid NULL | составной FK same project |
| customer_request_id | uuid NULL | |
| emergency_authorization_id | uuid NULL FK | §13.5 |
| git_branch, commit_sha, pull_request_url | text NULL | |
| idempotency_key | text NULL | `UNIQUE(project_id, idempotency_key)` §10.4 |
| source_channel | WEB / TELEGRAM / INVESTIGATION / AI_SUGGESTION / API | |
| version | int | optimistic lock |
| created_at, updated_at, closed_at | | |

Индексы: `(project_id, status)`, `(assignee_id, status)`, `(project_id, type)`, FTS `search tsvector` (title+description) для дедупликации.

### task_events (append-only, §10.4)
`id, task_id, project_id, event_type (CREATED, STATUS_CHANGED, DESCRIPTION_CHANGED, ASSIGNED, UNASSIGNED, PRIORITY_CHANGED, COMMENT_ADDED, SPEC_LINKED, SPEC_VERSION_APPROVED, CUSTOMER_APPROVAL_EVENT, INVESTIGATION_LINKED, CHANGE_LINKED, SYSTEM), actor_id NULL, actor_kind, from_value jsonb, to_value jsonb, reason text, occurred_at, request_id`. Индекс `(task_id, occurred_at)`.

### task_comments
`id, task_id, author_id, body, created_at, edited_at NULL, deleted_at NULL` — правки/удаления фиксируются в `task_events`.

### task_checklists
`id, task_id, position, text, is_done, done_by, done_at`.

### task_dependencies
`task_id, depends_on_task_id, kind (BLOCKS, RELATES), PK(task_id, depends_on_task_id)`, `CHECK (task_id <> depends_on_task_id)`; циклы проверяются сервисом (рекурсивный CTE).

### task_attachments
`id, task_id, evidence_id NULL, file_name, mime_type, size_bytes, storage_key, sha256, uploaded_by, uploaded_at`.

### emergency_authorizations (§13.5)
`id, project_id, task_id, incident_reference, justification, authorized_by, authorized_at, expires_at, post_incident_spec_id NULL, status (ACTIVE, CLOSED_COMPLIANT, OVERDUE)`.

---

## 7. Investigations

### external_systems
`code text PK (AMOCRM, HH, MOCK, ...), name, connector_kind, capabilities jsonb` — справочник.

### external_connections
`id, project_id, external_system_code FK, name, base_url (напр. https://<subdomain>.amocrm.ru), auth_kind (OAUTH2, API_TOKEN, NONE), secret_id FK secrets, scopes text[], status (ACTIVE, NEEDS_REAUTH, DISABLED, ERROR), last_health_at, last_health_status, rate_limit_per_sec numeric, created_by, created_at`.

### external_connection_permissions
`connection_id, user_id, permission (USE_IN_INVESTIGATION, MANAGE), granted_by, granted_at, PK(connection_id, user_id, permission)`.

### api_quota_usage
`connection_id, window_start timestamptz, requests int, PK(connection_id, window_start)` — защита квот (§29).

### investigations
| Колонка | Тип | Примечание |
|---|---|---|
| id, number | uuid, int | `INV-000012` |
| project_id | uuid FK | |
| type | text CHECK IN (INCIDENT, BUG_INVESTIGATION, INTEGRATION_FAILURE, DATA_MISMATCH, WORKFLOW_FAILURE, USER_ACTION_REVIEW, API_FAILURE, HISTORICAL_CASE) | §14.2 |
| status | text CHECK IN (CREATED, WAITING_FOR_ACCESS, COLLECTING_DATA, DATA_COLLECTION_COMPLETED, ANALYZING, WAITING_FOR_ADDITIONAL_DATA, REPORT_READY, ROOT_CAUSE_CONFIRMED, ROOT_CAUSE_NOT_CONFIRMED, CLOSED, FAILED) | §14.13 |
| title, problem_description | text | |
| external_system_code | text NULL | основной источник |
| primary_object_type, primary_object_id | text NULL | |
| time_from, time_to | timestamptz NULL | `CHECK (time_from IS NULL OR time_to IS NULL OR time_from <= time_to)` |
| timezone | text NULL | как указал пользователь (для отображения) |
| responsible_user_ref | text NULL | пользователь во внешней системе |
| request_id, correlation_id | text NULL | |
| expected_behavior, actual_behavior | text NULL | |
| created_by, created_at, updated_at, closed_at | | |

### investigation_objects
`id, investigation_id, external_system_code, object_type, object_id, role (PRIMARY, RELATED), discovered_via (USER, CONNECTOR), UNIQUE(investigation_id, external_system_code, object_type, object_id)`.

### investigation_data_sources
`id, investigation_id, connection_id NULL, source_kind (CONNECTOR, LOG_UPLOAD, MANUAL, BACKEND_LOGS), status (PENDING, COLLECTING, COMPLETED, PARTIAL, FAILED, NO_ACCESS), requests_made int, items_collected int, started_at, finished_at, error jsonb, missing_info text[]` — §14.7 «зафиксировать недостающую информацию».

### investigation_evidence (immutable)
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| investigation_id | uuid FK | |
| data_source_id | uuid NULL | |
| kind | API_RESPONSE / LOG_FILE / SCREENSHOT / DOCUMENT / NOTE | |
| request_method, request_url_sanitized | text NULL | без токенов |
| response_status | int NULL | |
| collected_at | timestamptz | |
| content_type | text | |
| storage | INLINE / FILE | |
| content | bytea NULL | ≤ 1 MiB inline (sanitized) |
| storage_key | text NULL | файл в volume `evidence/` |
| sha256 | bytea NOT NULL | хеш сохранённого (sanitized) содержимого |
| redactions | jsonb | какие поля замаскированы (без значений) |
| created_by | uuid NULL | |

Триггер `forbid_update_delete()`. Используется и для вложений Customer Approval (RECORDED_EXTERNAL) — тогда `investigation_id NULL`, `owner_kind/owner_id` **(таблица называется в коде `evidence`; в ТЗ — investigation_evidence; решено объединить [OQ-2])**.

### investigation_events (Timeline, §14.8)
| Колонка | Тип |
|---|---|
| id | uuid PK |
| investigation_id | uuid FK |
| external_system_code | text (или `INTERNAL_BACKEND`) |
| source_event_id | text NULL |
| event_type | text (нормализованный словарь: OBJECT_CREATED, FIELD_CHANGED, STATUS_CHANGED, NOTE_ADDED, WEBHOOK_SENT, WEBHOOK_RECEIVED, API_CALL, ERROR, …) |
| object_type, object_id | text |
| actor | text NULL |
| occurred_at | timestamptz NULL — фактическое время события |
| sent_at | timestamptz NULL — время отправки |
| received_at | timestamptz NULL — время получения |
| processed_at | timestamptz NULL — время обработки |
| sort_at | timestamptz NOT NULL — выбранное для сортировки (occurred → sent → received → processed) |
| sort_basis | text CHECK IN (OCCURRED, SENT, RECEIVED, PROCESSED) — какое время использовано (прозрачность, §14.8 «не выдавать время получения за время изменения») |
| request_id, correlation_id, webhook_id | text NULL |
| source_reference | text |
| evidence_id | uuid FK NOT NULL — каждое событие подтверждено evidence |
| normalized_data | jsonb |
| created_at | timestamptz |

`UNIQUE (investigation_id, external_system_code, source_event_id)` (где source_event_id не NULL) — повторный сбор не дублирует. Индексы `(investigation_id, sort_at)`, `(investigation_id, request_id)`, `(investigation_id, correlation_id)`, `(investigation_id, object_id)`.

### investigation_event_links (корреляция, §14.9)
`id, investigation_id, event_a_id, event_b_id, match_type (REQUEST_ID, CORRELATION_ID, EXTERNAL_OBJECT_ID, INTERNAL_OBJECT_ID, WEBHOOK_ID, EVENT_ID, TIME_PROXIMITY), certainty (EXACT, HYPOTHESIS), time_delta_ms NULL, created_by_kind (SYSTEM, USER, AI)`. `CHECK (match_type <> 'TIME_PROXIMITY' OR certainty = 'HYPOTHESIS')` — совпадение только по времени не может быть фактом.

### investigation_findings
`id, investigation_id, classification (FACT, HYPOTHESIS, UNKNOWN), category (WHAT, WHEN, TRIGGER, SOURCE_SYSTEM, PROPAGATION, FAILURE_STAGE, EXECUTED_OPS, NOT_EXECUTED_OPS, DATA_CHANGED, DATA_UNCHANGED, ROOT_CAUSE, CONSEQUENCES), statement, evidence_ids uuid[] , event_ids uuid[], ai_generated bool, created_by, created_at, superseded_by NULL`. Правило: FACT требует непустого `evidence_ids` — `CHECK (classification <> 'FACT' OR cardinality(evidence_ids) > 0)`.

### investigation_hypotheses
`id, investigation_id, statement, supporting_finding_ids uuid[], contradicting_finding_ids uuid[], status (OPEN, CONFIRMED, REJECTED), confirmed_by NULL, confirmation_evidence_ids uuid[], ai_generated`. Подтверждение гипотезы до ROOT_CAUSE требует evidence + пользователя (не AI).

### investigation_reports
`id, investigation_id, version int, status (DRAFT, FINAL), content jsonb (20 разделов §14.12), rendered_markdown text, content_hash, generated_by_kind (SYSTEM, USER, AI_ASSISTED), created_by, created_at`. FINAL — неизменяем.

### investigation_related_tasks
`investigation_id, task_id, finding_id NULL, relation (FIX, IMPROVEMENT, FEATURE, FOLLOW_UP), PK(investigation_id, task_id)`, `UNIQUE(investigation_id, finding_id) WHERE finding_id IS NOT NULL` — не создавать дубликаты (§14.14).

---

## 8. AI

### ai_providers
`code PK (MOCK, ANTHROPIC), name, enabled bool, health_status (UNKNOWN, HEALTHY, DEGRADED, DOWN), circuit_state (CLOSED, OPEN, HALF_OPEN), circuit_opened_at, last_error, updated_at`.

### ai_models
`id PK text (`claude-sonnet-5`, `claude-opus-4-8`, `mock-standard`), provider_code FK, display_name, tier (STANDARD, COMPLEX), budget_category (SONNET, OPUS) [обобщённо: STANDARD/COMPLEX], max_context_tokens, max_output_tokens, enabled bool, is_test bool`.

### ai_model_pricing (§21.1)
`id, model_id FK, effective_from timestamptz, effective_to NULL, input_per_mtok_micro_usd bigint, output_per_mtok_micro_usd bigint, cache_write_per_mtok_micro_usd bigint NULL, cache_read_per_mtok_micro_usd bigint NULL, currency, source text (SPEC_PLANNING, PROVIDER_PRICE_LIST, OWNER_MANUAL), changed_by, created_at`. Exclusion constraint против пересечения периодов (`EXCLUDE USING gist (model_id WITH =, tstzrange(effective_from, effective_to) WITH &&)`). Историческая цена не меняется — изменение = новая строка.

Seed (значения из ТЗ, для планирования, **[OQ-12]**):

| model_id | input / 1M | output / 1M |
|---|---:|---:|
| claude-sonnet-5 | 3 000 000 µ$ ($3) | 15 000 000 µ$ ($15) |
| claude-opus-4-8 | 15 000 000 µ$ ($15) | 75 000 000 µ$ ($75) |

### ai_operation_routes (§21.2)
`operation text PK (TASK_CLASSIFICATION, REQUIREMENT_EXTRACTION, CLARIFICATION_GENERATION, SPEC_DRAFT, SPEC_REVIEW, CODEBASE_ANALYSIS, INCIDENT_TIMELINE_EXPLANATION, ROOT_CAUSE_INVESTIGATION, COMPLEX_ARCHITECTURE_ANALYSIS, LARGE_INTEGRATION_INVESTIGATION, FINAL_COMPLEX_REVIEW), default_model_id, escalation_model_id NULL, escalation_allowed bool, default_priority (P1, P2, P3), max_output_tokens int, enabled bool, updated_by, updated_at`.

### ai_budget_periods (§22.1, §22.12)
| Колонка | Тип | Примечание |
|---|---|---|
| id | uuid PK | |
| period_start | date UNIQUE | 1-е число месяца (Asia/Almaty) |
| period_end | date | |
| timezone | text DEFAULT 'Asia/Almaty' | |
| total_limit_micro_usd | bigint | 50 000 000 по умолчанию |
| spent_micro_usd | bigint DEFAULT 0 | фактические расходы |
| reserved_micro_usd | bigint DEFAULT 0 | незавершённые резервы |
| thresholds_notified | int[] DEFAULT '{}' | {50,70,80,90,100} уже отправленные |
| status | OPEN / CLOSED | |
| CHECK | `spent_micro_usd + reserved_micro_usd <= total_limit_micro_usd + overrun_tolerance` | см. ниже |

> Фактическая стоимость может немного превысить резерв только если провайдер вернул больше токенов, чем `max_tokens` (не должно происходить) или изменилась цена — такие случаи логируются как `BUDGET_ANOMALY`; CHECK на БД — страховка с допуском 0 по умолчанию **[уточнить в Phase 14]**.

### ai_budget_allocations (§22.2)
`period_id FK, category (STANDARD_SONNET, COMPLEX_OPUS, RESERVE), limit_micro_usd, spent_micro_usd, reserved_micro_usd, PK(period_id, category)`. Seed: 35/10/5 USD. `CHECK sum(limit) = total_limit` — проверяется сервисом при изменении.

### ai_user_budgets (§22.6)
`id, user_id, period_kind (DAILY, MONTHLY), model_id NULL, operation NULL, limit_micro_usd, set_by, set_at, UNIQUE(user_id, period_kind, model_id, operation)` (NULL-safe через `NULLS NOT DISTINCT`).

### ai_project_budgets (§22.7)
`project_id, period_id, limit_micro_usd, set_by, PK(project_id, period_id)`. Сумма проектных лимитов может быть ≥ глобального; превышение глобального невозможно, т.к. глобальная проверка выполняется всегда.

### ai_runs (= запись запроса и стоимости, §22.8)
| Колонка | Тип |
|---|---|
| id | uuid PK |
| idempotency_key | text UNIQUE NOT NULL |
| period_id | uuid FK |
| provider_code, model_id | text |
| operation | text |
| priority | P1/P2/P3 |
| project_id, user_id, task_id, investigation_id, spec_version_id | uuid NULL |
| parent_run_id | uuid NULL — для эскалации Sonnet → Opus (§21.3 п.7) |
| escalation_reason | text NULL — видно пользователю (§21.3) |
| status | RESERVED, RUNNING, SUCCEEDED, FAILED, CANCELLED, REJECTED_BUDGET, STALE_RESERVATION |
| estimated_input_tokens, max_output_tokens | int |
| reserved_micro_usd | bigint |
| input_tokens, output_tokens, cache_write_tokens, cache_read_tokens | int NULL — фактические |
| actual_micro_usd | bigint NULL |
| pricing_id | uuid FK ai_model_pricing — снимок цены |
| currency | text |
| request_id | text |
| provider_response_id | text NULL |
| duration_ms | int NULL |
| error_class | text NULL (RATE_LIMIT, OVERLOADED, AUTH, INVALID_REQUEST, TIMEOUT, NETWORK, REFUSAL, BUDGET) |
| is_test | bool — MockAIProvider |
| input_hash | bytea — для кеша/дедупликации |
| created_at, finished_at | |

Индексы для отчётов: `(period_id, model_id)`, `(period_id, project_id)`, `(period_id, user_id)`, `(period_id, operation)`, `(created_at)`.

### ai_usage
Материализованные агрегаты (день × проект × пользователь × модель × операция) для Dashboard; пересчитываются из `ai_runs` (источник правды). Может быть VIEW в MVP.

### ai_provider_events
`id, provider_code, event_type (HEALTH_OK, HEALTH_FAIL, CIRCUIT_OPEN, CIRCUIT_CLOSE, RATE_LIMITED, BUDGET_BLOCK, MODE_CHANGED), details jsonb, occurred_at`.

### ai_processing_queue
`id, operation, priority, subject_type, subject_id, project_id, requested_by, idempotency_key UNIQUE, input_ref jsonb, status (PENDING, RUNNING, DONE, FAILED, WAITING_FALLBACK, CANCELLED), attempts, run_at, locked_until, last_error, result_ref jsonb, created_at`. При `AI_BUDGET_EXCEEDED`/`AI_UNAVAILABLE` — задания переходят в `WAITING_FALLBACK` без бесконечных ретраев (§22.4, §24).

### ai_cache
`cache_key bytea PK (sha256(operation, model, prompt_version, input_hash)), operation, model_id, result jsonb, source_versions jsonb (commit sha / spec version / ...), created_at, expires_at NULL, hits int`. Инвалидируется при изменении `source_versions` (§23.2).

### ai_suggestions
`id, run_id FK, target_type (TASK, REQUIREMENT, SPEC_SECTION, FINDING, REPORT), target_id, payload jsonb, status (PROPOSED, ACCEPTED, REJECTED), decided_by, decided_at` — AI-результаты применяются только после решения человека.

---

## 9. Changes & Approval

### changes (§17)
| Колонка | Тип |
|---|---|
| id, number | uuid, bigint (`CHG-000045`) |
| task_id | uuid NOT NULL (составной FK same project) |
| project_id | uuid |
| author_id | uuid NULL; author_kind (USER, AI, SYSTEM) |
| ai_run_id | uuid NULL |
| change_type | CODE_CHANGE, DATABASE_CHANGE, API_CHANGE, CONFIGURATION_CHANGE, DEVOPS_CHANGE, DOCUMENTATION_CHANGE, REFACTOR |
| description, reason | text |
| before_refs, after_refs | jsonb |
| diff | text (или storage_key для больших) |
| commit_sha | text NULL |
| approval_id | uuid NULL FK approvals |
| verification_results | jsonb |
| risk_level | LOW, MEDIUM, HIGH, CRITICAL |
| status | PROPOSED, WAITING_APPROVAL, APPROVED, EXECUTING, COMPLETED, FAILED, PARTIALLY_COMPLETED, REVERTED, REJECTED |
| created_at, updated_at | |

`CHECK (author_kind <> 'AI' OR ai_run_id IS NOT NULL)`; переход в `EXECUTING` требует `approval_id` с consumed approval для действий с policy `AI_EXECUTE` (сервис + проверка в транзакции).

### change_files
`id, change_id, path, operation (ADD, MODIFY, DELETE, RENAME), old_path NULL, before_sha, after_sha`.

### change_reports
`id, change_id, kind (EXECUTION, VERIFICATION, ROLLBACK), content jsonb, created_at`.

### approvals (технический Approval Manager, §16)
| Колонка | Тип |
|---|---|
| id | uuid PK |
| project_id | uuid NULL |
| change_id | uuid NULL |
| action_type | text (напр. `executor.docker.restart`, `db.migration.apply`) |
| risk_level | LOW, MEDIUM, HIGH, CRITICAL |
| payload | jsonb NOT NULL (canonical) |
| payload_hash | bytea NOT NULL |
| summary | text NOT NULL (человекочитаемое) |
| requested_by | uuid |
| required_approver_permission | text (`can_approve_changes`) |
| requires_independent_approver | bool |
| status | PENDING, APPROVED, REJECTED, EXPIRED, CONSUMED, INVALIDATED |
| decided_by, decided_at, decision_comment | |
| expires_at | timestamptz NOT NULL |
| consumed_at | timestamptz NULL |
| consumed_execution_id | uuid NULL |

- `CHECK (NOT requires_independent_approver OR decided_by IS NULL OR decided_by <> requested_by)`.
- Payload и хеш неизменяемы (триггер). Изменение payload = новая запись; старая → `INVALIDATED`.
- Потребление: `UPDATE approvals SET status='CONSUMED', consumed_at=now() WHERE id=$1 AND status='APPROVED' AND expires_at > now() AND payload_hash=$2 RETURNING id` — ровно один успешный вызов.

### tool_executions (Restricted Executor, §18)
`id, approval_id NULL, change_id NULL, command_id text (из allowlist), args jsonb, requested_by, started_at, finished_at, exit_code, stdout_redacted text (обрезано), stderr_redacted text, status (RUNNING, SUCCEEDED, FAILED, TIMEOUT, DENIED)`. Append-only (кроме завершения).

---

## 10. System

### conversations / messages
`conversations(id, channel (TELEGRAM, WEB), user_id, project_id NULL, kind (BUG_CREATION, FEATURE_CREATION, TASK_CREATION, CLARIFICATION_ANSWER, LOGIN), state jsonb, status (ACTIVE, COMPLETED, CANCELLED, EXPIRED), expires_at, created_at, updated_at)`; `messages(id, conversation_id, direction (IN, OUT), telegram_message_id NULL, text_redacted, created_at)`.

### telegram_updates
`update_id bigint PK, received_at, processed_at NULL, status (RECEIVED, PROCESSED, IGNORED, FAILED), telegram_user_id, kind` — дедупликация (§Phase 5). Хранить 30 дней.

### telegram_callbacks
`id text PK (короткий, 16–22 символа base62), user_id, action, payload jsonb, expires_at, used_at NULL` — для `callback_data`.

### notifications (outbox, §25)
`id, user_id, event_type (TASK_CREATED, TASK_ASSIGNED, TASK_STATUS_CHANGED, CLARIFICATION_REQUIRED, SPEC_READY, CUSTOMER_APPROVAL_REQUIRED, CUSTOMER_CHANGES_REQUESTED, SPEC_APPROVED, INVESTIGATION_COMPLETED, ROOT_CAUSE_NOT_CONFIRMED, APPROVAL_REQUIRED, CHANGE_COMPLETED, CHANGE_FAILED, AI_PROVIDER_UNAVAILABLE, BUDGET_WARNING, BUDGET_EXCEEDED), channel (TELEGRAM, DASHBOARD), title, body, link_url, dedup_key UNIQUE, status (PENDING, SENT, FAILED, SKIPPED), attempts, next_attempt_at, sent_at, read_at, created_at`.

### notification_preferences
`user_id, event_type, channel, enabled, PK(user_id, event_type, channel)`.

### audit_logs (append-only, §34.9)
`id bigserial PK, occurred_at, actor_kind, actor_id, channel, action text (напр. task.status_changed, spec.version_frozen, customer_approval.approved, budget.limit_changed), project_id NULL, resource_type, resource_id, before jsonb, after jsonb (с redaction), request_id, ip, prev_hash bytea, hash bytea`. Hash-chain (`hash = sha256(prev_hash ‖ canonical(row))`) — tamper-evidence; проверка цепочки — задача System Health **[OQ-25]**. Триггер `forbid_update_delete()`; роль приложения в БД не имеет прав `UPDATE/DELETE/TRUNCATE` на эту таблицу.

### system_events (transactional outbox)
`id bigserial PK, event_type, aggregate_type, aggregate_id, project_id NULL, payload jsonb, occurred_at, dispatched_at NULL` + `event_consumers(consumer, last_event_id)`.

### jobs
`id, kind, payload jsonb, priority int, status (PENDING, RUNNING, SUCCEEDED, FAILED, CANCELLED), attempts, max_attempts, run_at, locked_until, locked_by, last_error, dedup_key UNIQUE NULL, created_at, finished_at`. Индекс `(status, run_at, priority) WHERE status='PENDING'`.

### idempotency_keys
`scope text (user_id + endpoint), key text, request_hash bytea, response_status int, response_body jsonb, created_at, expires_at, PK(scope, key)`.

### system_settings
`key text PK, value jsonb, updated_by, updated_at` — denylist проектов/хостов, глобальные флаги AI (`ai_opus_disabled`, `ai_globally_disabled`), лимиты.

---

## 11. Роли PostgreSQL

| Роль | Права |
|---|---|
| `pam_migrator` | владелец схемы, DDL (используется только командой `migrate`) |
| `pam_app` | SELECT/INSERT/UPDATE/DELETE на бизнес-таблицах; **только SELECT/INSERT** на `audit_logs`, `access_audit_logs`, `task_events`, `customer_approval_events`, `investigation_evidence`, `requirement_history`; без DDL |
| `pam_readonly` | SELECT (для бэкап-проверок, отладки) |

---

## 12. Индексы, производительность, хранение

- Ожидаемый объём (личная платформа): тысячи задач, десятки тысяч событий timeline, сотни тысяч `code_symbols` — один инстанс PostgreSQL достаточен.
- Партиционирование не требуется в MVP; кандидаты на будущее — `investigation_events`, `audit_logs`, `ai_runs` (по месяцу).
- Retention: `telegram_updates` 30 дней, `user_sessions` истёкшие — 30 дней, `idempotency_keys` 7 дней, `jobs` завершённые — 30 дней. Бизнес-данные и аудит — без удаления.
- Бэкапы: ежедневный `pg_dump -Fc` + хранение 14 дней локально + offsite **[OQ-26]**; еженедельная тестовая проверка восстановления (Phase 16). Evidence-файлы в volume — бэкапятся вместе.

---

## 13. Порядок миграций (по фазам)

| Миграция | Phase | Таблицы |
|---|---|---|
| 0001_platform | 1 | system_settings, jobs, system_events, event_consumers, idempotency_keys, функции set_updated_at / forbid_update_delete |
| 0002_users_access | 2 | users, permissions (+seed), role_permission_templates (+seed), user_permissions, user_invitations, user_sessions, login_codes, access_audit_logs, audit_logs |
| 0003_projects | 3 | projects, project_settings, project_execution_policies, project_counters, project_members, project_permissions, servers, secrets, repositories |
| 0004_tasks | 4 | tasks, task_events, task_comments, task_checklists, task_dependencies, task_attachments, emergency_authorizations |
| 0005_telegram_notifications | 5 | conversations, messages, telegram_updates, telegram_callbacks, notifications, notification_preferences |
| 0006_customers_requirements | 6 | customers, project_customers, customer_contacts, customer_requests, requirements, requirement_history, requirement_clarifications, requirement_answers |
| 0007_specifications | 6 | feature_specs, spec_versions, specification_sections, clarification_requests, clarification_answers, spec_reviews (+ FK tasks.specification_id) |
| 0008_customer_approval | 7 | customer_contact_approval_rights, customer_approvals, customer_approval_events |
| 0009_investigations | 9 | external_systems, external_connections, external_connection_permissions, api_quota_usage, investigations, investigation_objects, investigation_data_sources, investigation_evidence, investigation_events, investigation_event_links, investigation_findings, investigation_hypotheses, investigation_reports, investigation_related_tasks |
| 0010_changes_approvals | 11 | changes, change_files, change_reports, approvals, tool_executions |
| 0011_intelligence_knowledge | 12 | repository_scans, scanned_files, code_symbols, code_references, project_documents, project_knowledge |
| 0012_ai | 13–14 | ai_providers, ai_models, ai_model_pricing, ai_operation_routes, ai_budget_periods, ai_budget_allocations, ai_user_budgets, ai_project_budgets, ai_runs, ai_usage, ai_provider_events, ai_processing_queue, ai_cache, ai_suggestions |

> Таблица `project_knowledge` может понадобиться раньше (Phase 7 — запись утверждённых ТЗ). Тогда она переносится в 0008.
