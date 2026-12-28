# API SPECIFICATION — Personal AI Development Manager

**Статус:** Phase 0 — Draft v0.1 (обзор контракта; машиночитаемый `openapi.yaml` создаётся в Phase 1 и становится источником правды)
**Связанные документы:** [ARCHITECTURE](ARCHITECTURE.md) · [SECURITY_DESIGN](SECURITY_DESIGN.md) · [DATABASE_DESIGN](DATABASE_DESIGN.md)

---

## 1. Общие соглашения

| Тема | Решение |
|---|---|
| Base URL | `https://<host>/api/v1` |
| Формат | JSON, UTF-8, `Content-Type: application/json`. Имена полей — `snake_case`. |
| Аутентификация | Cookie-сессия `__Host-pam_session` (SECURITY_DESIGN §2.3). Публичные исключения: `/auth/login/*`, `/review/{token}` (свой токен), `/healthz`, `/readyz`. |
| CSRF | `X-CSRF-Token` для `POST/PUT/PATCH/DELETE`. |
| Время | RFC 3339 в UTC (`2026-12-24T09:15:00Z`). Отображение в timezone пользователя — на клиенте. |
| ID | UUID в `id`; человекочитаемый ключ — отдельным полем `key` (`ATT-42`, `CHG-000045`). Пути принимают UUID; поиск по ключу — `GET /tasks?key=ATT-42`. |
| Деньги | Целые микро-доллары `*_micro_usd` + для удобства `*_usd` строкой (`"12.345678"`). |
| Пагинация | Cursor: `?limit=50&cursor=<opaque>` → `{ "items": [...], "next_cursor": "..." \| null }`. Максимум `limit=200`. |
| Фильтры/сортировка | Query-параметры, сортировка `?sort=-updated_at` по allowlist полей. |
| Idempotency | `Idempotency-Key: <uuid>` обязателен для POST, создающих сущности (задачи, запросы, расследования, changes, приглашения). Повтор → тот же ответ; другой body с тем же ключом → `409 idempotency_conflict`. |
| Optimistic locking | Редактируемые сущности возвращают `version`; `PATCH` требует `If-Match: <version>` или поле `version` → при конфликте `409 version_conflict`. |
| Переходы статусов | Не через `PATCH status`, а через action-эндпоинты (`POST /tasks/{id}/transitions`) — сервер проверяет state machine и гейты. |
| Request ID | Сервер возвращает `X-Request-ID` (или принимает от клиента), он же в логах и аудите. |

### 1.1. Ошибки

```json
{
  "error": {
    "code": "spec_not_approved",
    "message": "Task ATT-42 cannot move to READY: specification SPEC-7 has no APPROVED version.",
    "details": { "task_id": "…", "specification_id": "…", "current_spec_status": "PENDING_CUSTOMER_APPROVAL" },
    "request_id": "01JF…"
  }
}
```

| HTTP | code (примеры) | Когда |
|---|---|---|
| 400 | `validation_failed`, `invalid_json` | ошибка формата/валидации (`details.fields`) |
| 401 | `unauthenticated`, `session_expired` | нет/недействительна сессия |
| 403 | `forbidden` | нет права (объект доступен для просмотра, но действие запрещено) |
| 404 | `not_found` | нет объекта **или** нет доступа к проекту объекта (не раскрываем существование) |
| 409 | `version_conflict`, `idempotency_conflict`, `invalid_transition`, `duplicate` | конфликт состояния |
| 412 | `precondition_failed` | отсутствует `If-Match` где требуется |
| 422 | `spec_not_approved`, `approval_expired`, `payload_hash_mismatch`, `independent_approver_required`, `spec_version_frozen` | нарушение бизнес-правила |
| 429 | `rate_limited`, `ai_budget_exceeded` | лимиты (`Retry-After`) |
| 503 | `ai_unavailable`, `connector_unavailable` | внешняя зависимость недоступна (ядро продолжает работать) |

---

## 2. Auth — `/api/v1/auth`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| POST | `/auth/login/request-code` | public, rate-limited | `{ "telegram": "@username" \| "123456789" }` → всегда `202` (без перечисления пользователей) |
| POST | `/auth/login/verify` | public, rate-limited | `{ "telegram": "...", "code": "123456" }` → `200` + Set-Cookie, `{ user, csrf_token }` |
| POST | `/auth/logout` | auth | отзыв текущей сессии |
| GET | `/auth/me` | auth | текущий пользователь, effective permissions (глобальные + по проектам), `csrf_token`, timezone |
| GET | `/auth/sessions` | auth | свои активные сессии |
| DELETE | `/auth/sessions/{id}` | auth | отозвать свою сессию |

## 3. Users / Invitations / Permissions

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/users` | can_manage_users | список, фильтры `role`, `status` |
| GET | `/users/{id}` | can_manage_users или сам пользователь | |
| PATCH | `/users/{id}` | can_manage_users (+ ограничения §3.3) | `display_name`, `role`, `timezone` |
| GET | `/users/memberships` | OWNER | кто в каких активных проектах |
| PUT | `/users/{id}/access` | OWNER | `role`, `project_ids`: роль и полный список активных проектов; новая роль заменяет права |
| POST | `/users/{id}/deactivate` | can_manage_users | немедленный отзыв сессий (§6.3) |
| POST | `/users/{id}/reactivate` | OWNER | |
| PATCH | `/users/me/preferences` | auth | timezone, notification preferences |
| POST | `/invitations` | can_manage_users | `{ role, intended_telegram_id?, global_permissions[], project_grants[] }` → `{ id, invite_link, expires_at }` (ссылка показывается один раз) |
| GET | `/invitations` | can_manage_users | |
| POST | `/invitations/{id}/revoke` | can_manage_users | |
| PATCH | `/invitations/{id}` | OWNER | `role`, `project_ids` неиспользованного приглашения; ссылка не меняется |
| GET | `/permissions` | auth | справочник прав + шаблоны ролей |
| GET | `/users/{id}/permissions` | can_manage_users | глобальные + по проектам |
| PUT | `/users/{id}/permissions` | can_manage_users | замена набора глобальных прав (нельзя выдать отсутствующее у себя) |
| PUT | `/projects/{id}/members/{user_id}/permissions` | can_manage_projects в проекте | права в проекте |

## 4. Projects — `/api/v1/projects`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/projects` | auth (только доступные) | `?status=ACTIVE` |
| POST | `/projects` | can_manage_projects | `{ key, name, description, tech_stack[], environment }` |
| GET | `/projects/{id}` | can_view_project | |
| PATCH | `/projects/{id}` | can_manage_projects | |
| POST | `/projects/{id}/archive` / `/unarchive` | can_manage_projects | |
| GET/PUT | `/projects/{id}/settings` | view / can_manage_projects | spec_required_task_types, ai_enabled, … |
| GET | `/projects/{id}/execution-policies` | can_view_project | |
| PUT | `/projects/{id}/execution-policies/{action_type}` | **OWNER** | `{ policy: SELF_SERVICE\|AI_PREPARE\|AI_EXECUTE\|BLOCKED }` |
| GET | `/projects/{id}/members` | can_view_project | |
| POST | `/projects/{id}/members` | can_manage_projects | `{ user_id, project_role, permissions? }` |
| DELETE | `/projects/{id}/members/{user_id}` | can_manage_projects | |
| GET | `/projects/{id}/changes` | can_view_project | Change History |

## 5. Repositories & Intelligence — `/api/v1/repositories`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/repositories?project_id=` | can_view_repository | |
| POST | `/repositories` | can_manage_projects | `{ project_id, provider, url, default_branch, credential: { kind, value } }` — секрет шифруется, назад не возвращается; denylist-проверка (§2.2 ТЗ) |
| PATCH | `/repositories/{id}` | can_manage_projects | |
| POST | `/repositories/{id}/test-connection` | can_manage_projects | read-only `git ls-remote` |
| POST | `/repositories/{id}/scans` | can_view_repository | `{ mode: FULL\|INCREMENTAL }` → `202 { scan_id }` |
| GET | `/repositories/{id}/scans` / `/scans/{scan_id}` | can_view_repository | статус, статистика, ошибки |
| GET | `/repositories/{id}/structure` | can_view_repository | дерево, языки, фреймворки, зависимости |
| GET | `/repositories/{id}/symbols?kind=ROUTE&q=` | can_view_code | |
| GET | `/repositories/{id}/files?path=` | can_view_code | содержимое (redacted; denylist-файлы недоступны) |

## 6. Knowledge — `/api/v1/knowledge`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/knowledge?project_id=&type=&q=` | can_view_project | FTS-поиск (`q`) с ранжированием и подсветкой |
| POST | `/knowledge` | can_edit_tasks (в проекте) **[OQ-6]** | |
| GET/PATCH | `/knowledge/{id}` | view / edit | |
| POST | `/knowledge/{id}/verify` | can_manage_projects | verification_status |

## 7. Customers & Requirements

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET/POST | `/customers` | can_view_project / can_manage_projects | |
| GET/PATCH | `/customers/{id}` | | |
| POST | `/customers/{id}/projects` | can_manage_projects | привязка к проекту |
| GET/POST | `/customers/{id}/contacts` | | |
| PATCH | `/customers/{id}/contacts/{contact_id}` | can_manage_projects | |
| PUT | `/customers/{id}/contacts/{contact_id}/approval-rights/{project_id}` | **OWNER** | назначить уполномоченного approver'а |
| GET | `/requirements/requests?project_id=&status=` | can_view_tasks | |
| POST | `/requirements/requests` | can_create_tasks | исходный запрос заказчика (§11.2); `Idempotency-Key` |
| GET | `/requirements/requests/{id}` | can_view_tasks | + анализ: возможные дубликаты, недостающие поля, связанные ТЗ/задачи |
| POST | `/requirements/requests/{id}/analyze` | can_edit_tasks | детерминированный анализ (§11.3); AI-анализ — отдельно через `/ai/operations` |
| POST | `/requirements/requests/{id}/mark-duplicate` | can_edit_tasks | `{ duplicate_of }` |
| GET/POST | `/requirements?request_id=` | view / can_edit_tasks | структурированные требования |
| PATCH | `/requirements/{id}` | can_edit_tasks | новая версия в history |
| POST | `/requirements/clarifications` | can_edit_tasks | `{ request_id, requirement_id?, question, addressed_to_contact_id? }` |
| POST | `/requirements/clarifications/{id}/answers` | can_edit_tasks или REPORTER-автор запроса или контакт | |
| POST | `/requirements/requests/{id}/convert` | can_generate_specs | создать `feature_spec` + задачу |

## 8. Specifications — `/api/v1/specifications`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/specifications?project_id=&status=` | can_view_tasks | |
| POST | `/specifications` | can_generate_specs | `{ project_id, title, spec_type, request_id?, task_id? }` → spec + version 1 (DRAFT, шаблон секций) |
| GET | `/specifications/{id}` | can_view_tasks | spec + список версий + approved_version |
| GET | `/specifications/{id}/versions/{version_id}` | can_view_tasks | секции, статус, хеш (если frozen) |
| PUT | `/specifications/{id}/versions/{version_id}/sections/{section_key}` | can_generate_specs | `{ content, source_refs }`; `422 spec_version_frozen` для замороженных |
| POST | `/specifications/{id}/versions/{version_id}/transitions` | can_generate_specs | `{ to: ANALYSIS\|CLARIFICATION\|INTERNAL_REVIEW\|DRAFT }` |
| POST | `/specifications/{id}/versions/{version_id}/reviews` | can_edit_tasks (не автор — рекомендация) | внутренний review `{ decision, comments }` |
| POST | `/specifications/{id}/versions` | can_generate_specs | новая версия на основе `{ based_on_version_id, change_summary }` |
| GET | `/specifications/{id}/versions/{a}/diff/{b}` | can_view_tasks | посекционный diff версий |
| GET/POST | `/specifications/{id}/versions/{version_id}/clarifications` | view / can_generate_specs | |
| GET | `/specifications/{id}/versions/{version_id}/export?format=md\|html` | can_view_tasks | §7.5 ARCHITECTURE |

## 9. Customer Approvals — `/api/v1/customer-approvals`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| POST | `/customer-approvals` | can_submit_customer_approval | `{ spec_version_id, contact_id, channel, message? }` → версия замораживается (если ещё нет), `{ id, document_hash, review_link? }`; требование: версия в `INTERNAL_REVIEW` с положительным internal review **[OQ-9]** |
| GET | `/customer-approvals?project_id=&status=` | can_view_tasks | |
| GET | `/customer-approvals/{id}` | can_view_tasks | + события (evidence) |
| POST | `/customer-approvals/{id}/remind` | can_submit_customer_approval | повторное уведомление |
| POST | `/customer-approvals/{id}/cancel` | can_submit_customer_approval | |
| POST | `/customer-approvals/{id}/decision` | контакт-пользователь с правом утверждения (канал DASHBOARD_USER) | `{ decision: APPROVE\|REQUEST_CHANGES\|REJECT, comment, remarks[], document_hash }` |
| POST | `/customer-approvals/{id}/record-external` | OWNER, только если канал включён **[OQ-5]** | `{ decision, evidence_upload_id, comment }` |

### 9.1. Публичная страница заказчика (вне `/api/v1`, отдельный rate limit)

| Метод | Путь | Описание |
|---|---|---|
| GET | `/review/{token}` | HTML-страница (SPA-бандл review) |
| GET | `/api/review/{token}` | документ (замороженная версия), хеш, статус, данные заказчика без лишнего |
| POST | `/api/review/{token}/verify` | (если включено) запрос/проверка одноразового кода контакту |
| POST | `/api/review/{token}/decision` | `{ decision, comment, remarks[], document_hash }` — сервер сверяет хеш с замороженным; одноразово |

## 10. Tasks — `/api/v1/tasks`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/tasks?project_id=&status=&type=&assignee_id=&q=&key=` | can_view_tasks (REPORTER — свои) | |
| POST | `/tasks` | can_create_tasks (REPORTER — только BUG/FEATURE/GENERAL **[OQ-7]**) | `Idempotency-Key`; ответ содержит `possible_duplicates[]` |
| GET | `/tasks/{id}` | can_view_tasks | + checklist, dependencies, links, emergency status |
| PATCH | `/tasks/{id}` | can_edit_tasks | title, description, priority, type, execution_mode*, git-поля; `If-Match` |
| DELETE | `/tasks/{id}` | can_delete_tasks | только `PENDING/BACKLOG` без истории согласований, иначе → `CANCELLED` **[OQ-24]** |
| POST | `/tasks/{id}/transitions` | can_edit_tasks | `{ to, reason? }`; `422 spec_not_approved` при гейте |
| POST | `/tasks/{id}/assign` | can_assign_tasks | `{ assignee_id \| null }` (должен быть членом проекта) |
| GET | `/tasks/{id}/events` | can_view_tasks | история (§10.4) |
| GET/POST | `/tasks/{id}/comments` | view / can_view_tasks+участник | |
| PATCH/DELETE | `/tasks/{id}/comments/{comment_id}` | автор | |
| PUT | `/tasks/{id}/checklist` | can_edit_tasks | |
| POST/DELETE | `/tasks/{id}/dependencies` | can_edit_tasks | проверка циклов |
| POST | `/tasks/{id}/attachments` | can_edit_tasks / автор | multipart |
| POST | `/tasks/{id}/link-specification` | can_edit_tasks | `{ specification_id }` (тот же проект) |
| POST | `/tasks/{id}/emergency-authorization` | **OWNER** | `{ incident_reference, justification, expires_at }` (§13.5) |
| GET | `/projects/{id}/kanban` | can_view_tasks | колонки по статусам, WIP, разрешённые переходы для актора |

`execution_mode` может быть не выше политики проекта для данного типа действия (иначе `422`).

## 11. Investigations — `/api/v1/investigations`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/investigations?project_id=&status=&type=` | can_view_investigation | |
| POST | `/investigations` | can_create_investigation | поля §14.3 (неизвестные — опциональны); `Idempotency-Key` |
| GET/PATCH | `/investigations/{id}` | view / create | |
| POST | `/investigations/{id}/objects` | can_create_investigation | добавить объект |
| POST | `/investigations/{id}/collect` | can_create_investigation + доступ к подключению | `{ data_sources: [{ connection_id, object_type, object_id }] }` → `202`; статус → COLLECTING_DATA |
| GET | `/investigations/{id}/data-sources` | view | результаты сбора, недостающие данные, ошибки |
| POST | `/investigations/{id}/evidence` | can_create_investigation | загрузка лог-файла/документа (multipart) |
| GET | `/investigations/{id}/evidence/{evidence_id}` | view | метаданные + содержимое (sanitized) |
| GET | `/investigations/{id}/events?object_id=&request_id=&from=&to=&tz=` | view | Timeline (сортировка по `sort_at`, поле `sort_basis`) |
| POST | `/investigations/{id}/events` | can_create_investigation | ручное событие (обязательно evidence) |
| GET | `/investigations/{id}/correlations` | view | связи EXACT / HYPOTHESIS |
| POST | `/investigations/{id}/correlate` | can_create_investigation | запустить корреляцию |
| GET/POST | `/investigations/{id}/findings` | view / create | `{ classification, category, statement, evidence_ids[] }` (FACT без evidence → 422) |
| GET/POST/PATCH | `/investigations/{id}/hypotheses` | view / create | подтверждение требует evidence |
| POST | `/investigations/{id}/transitions` | can_create_investigation | статусы §14.13 |
| GET | `/investigations/{id}/reports` | view | версии отчёта |
| POST | `/investigations/{id}/reports` | can_create_investigation | сгенерировать (детерминированно) DRAFT |
| POST | `/investigations/{id}/reports/{report_id}/finalize` | can_create_investigation | FINAL (неизменяем) |
| GET | `/investigations/{id}/reports/{report_id}/export?format=md\|html\|json` | view | |
| POST | `/investigations/{id}/tasks` | can_create_tasks | создать BUG/IMPROVEMENT/FEATURE из finding (дедупликация) |

## 12. Connectors — `/api/v1/connectors`

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/connectors/systems` | auth | справочник (AMOCRM, HH, MOCK) + capabilities |
| GET | `/connectors/connections?project_id=` | can_view_investigation | без секретов |
| POST | `/connectors/connections` | can_manage_integrations | `{ project_id, system, name, base_url, auth_kind, credentials }` |
| GET | `/connectors/connections/{id}/oauth/start` | can_manage_integrations | redirect к провайдеру (amoCRM/HH OAuth) **[OQ-15/16]** |
| GET | `/connectors/oauth/callback` | state-параметр (CSRF-защита) | обмен кода на токены |
| POST | `/connectors/connections/{id}/health-check` | can_manage_integrations | |
| PATCH | `/connectors/connections/{id}` | can_manage_integrations | |
| POST | `/connectors/connections/{id}/disable` | can_manage_integrations | |
| PUT | `/connectors/connections/{id}/permissions/{user_id}` | can_manage_integrations | |

## 13. Changes & Approvals

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/changes?project_id=&task_id=&status=` | can_view_project | |
| POST | `/changes` | can_prepare_changes | `{ task_id (обязателен), change_type, description, reason, affected_files[], diff?, risk_level? }` |
| GET | `/changes/{id}` | can_view_project | + files, reports, approval |
| POST | `/changes/{id}/request-approval` | can_prepare_changes | создаёт технический approval (payload = canonical change) |
| POST | `/changes/{id}/transitions` | can_execute_changes / can_prepare_changes | COMPLETED / FAILED / PARTIALLY_COMPLETED / REVERTED (с отчётом) |
| POST | `/changes/{id}/reports` | can_prepare_changes | verification/execution report |
| GET | `/approvals?status=PENDING` | can_approve_changes | |
| GET | `/approvals/{id}` | can_approve_changes / инициатор | summary, payload, hash, риск, срок |
| POST | `/approvals/{id}/approve` | can_approve_changes (+ независимость для HIGH) | `{ payload_hash, comment }` — хеш должен совпасть |
| POST | `/approvals/{id}/reject` | can_approve_changes | |

## 14. DevOps / Executor

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/devops/diagnostics` | can_manage_servers | CPU/RAM/Disk, контейнеры, health app/PG/nginx, предупреждения |
| GET | `/devops/commands` | can_execute_devops | allowlist с описанием и уровнем риска |
| POST | `/devops/commands/{command_id}/run` | can_execute_devops | `{ args }`; read-only команды — сразу; мутирующие → `202` с approval |
| GET | `/devops/executions/{id}` | can_execute_devops | результат (redacted) |

## 15. AI — `/api/v1/ai` (не обязательны для работы ядра)

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/ai/status` | auth | `{ mode: AI_DISABLED\|AI_AVAILABLE\|AI_UNAVAILABLE\|AI_BUDGET_EXCEEDED\|FALLBACK_MODE, provider, provider_health, circuit_state, opus_enabled, is_mock }` — реальное состояние |
| GET | `/ai/models` | can_view_ai_usage | модели + действующие цены |
| PUT | `/ai/models/{model_id}/pricing` | can_manage_ai_budget | новая цена с `effective_from` (история сохраняется) |
| GET/PUT | `/ai/routes` / `/ai/routes/{operation}` | view / can_manage_ai_budget | маршрутизация §21.2 |
| GET | `/ai/budget` | can_view_ai_usage | текущий период: лимит, spent, reserved, remaining, allocations, пороги |
| PUT | `/ai/budget` | can_manage_ai_budget | `{ total_limit_micro_usd, allocations }`; > $50 → требует `{ confirm_above_default: true, confirmation_phrase }` |
| PUT | `/ai/budget/users/{user_id}` | can_manage_ai_budget | per-user лимиты |
| PUT | `/ai/budget/projects/{project_id}` | can_manage_ai_budget | per-project лимит |
| POST | `/ai/budget/exceptions` | can_manage_ai_budget | разовое разрешение сверх soft-лимита категории (не сверх общего) |
| PUT | `/ai/settings` | can_manage_ai_budget | `{ ai_enabled, opus_enabled }` |
| GET | `/ai/usage?from=&to=&group_by=project\|user\|operation\|model\|day` | can_view_ai_usage | агрегаты для дашборда §22.10 |
| GET | `/ai/usage/history` | can_view_ai_usage | помесячная история |
| GET | `/ai/runs?…` / `/ai/runs/{id}` | can_view_ai_usage | детали запроса: модель, токены, стоимость, причина эскалации |
| POST | `/ai/operations` | can_use_ai (+ can_generate_specs для SPEC_*) | `{ operation, subject_type, subject_id, priority? }` → `202 { queue_id, estimated_cost_usd, model }` или `429 ai_budget_exceeded` / `503 ai_unavailable` |
| GET | `/ai/operations/{queue_id}` | инициатор / can_view_ai_usage | статус, результат (как `ai_suggestions`) |
| POST | `/ai/suggestions/{id}/accept` / `/reject` | право на целевой объект | применение AI-предложения человеком |

## 16. Notifications / System / Audit

| Метод | Путь | Право | Описание |
|---|---|---|---|
| GET | `/notifications?unread=true` | auth | свои уведомления |
| POST | `/notifications/{id}/read` | auth | |
| GET/PUT | `/notifications/preferences` | auth | |
| GET | `/system/health` | can_manage_servers (кратко — auth) | DB, миграции, Telegram poller, воркеры, очереди, коннекторы, AI, бэкапы, проверка audit chain |
| GET/PUT | `/system/settings` | OWNER | denylist, лимиты, флаги |
| GET | `/audit-logs?actor_id=&project_id=&action=&from=&to=` | OWNER (ADMIN — по проектам **[OQ-6]**) | |
| GET | `/audit-logs/access-denied` | OWNER | access_audit_logs |
| GET | `/healthz` | public | liveness |
| GET | `/readyz` | public (внутр. сеть) | readiness |

---

## 17. Telegram-команды (не REST, тот же сервисный слой)

| Команда | Право | Поведение |
|---|---|---|
| `/start inv_<token>` | — | принятие приглашения |
| `/start` | зарегистрированный | меню |
| `/bug` | can_create_tasks | диалог: проект → заголовок → описание/шаги → ожидаемое/фактическое → вложения → подтверждение (кнопки) → задача `PENDING` (дедупликация: показ похожих) |
| `/feature` | can_create_tasks | аналогично, создаёт customer_request / задачу FEATURE **[OQ-7]** |
| `/task` | can_create_tasks | общая задача |
| `/my` | auth | мои задачи |
| `/status ATT-42` | can_view_tasks | краткий статус + ссылка |
| `/approvals` | can_approve_changes | ожидающие технические approvals (ссылка на Dashboard; approve — только в Dashboard для HIGH **[OQ-27]**) |
| `/budget` | can_view_ai_usage | краткий статус бюджета |
| `/cancel` | auth | прервать текущий диалог |
| `/help` | auth | |

---

## 18. Пример: создание задачи с гейтом

```http
POST /api/v1/tasks
Idempotency-Key: 7b0c7f1e-...
X-CSRF-Token: ...
{
  "project_id": "0193f...",
  "type": "FEATURE",
  "title": "Экспорт посещаемости в Excel",
  "description": "...",
  "priority": "P2"
}
→ 201
{
  "id": "0193f...", "key": "ATT-42", "status": "PENDING", "version": 1,
  "specification_id": null,
  "spec_required": true,
  "possible_duplicates": [ { "id": "...", "key": "ATT-17", "title": "Выгрузка посещаемости", "score": 0.61 } ]
}

POST /api/v1/tasks/0193f.../transitions
{ "to": "READY" }
→ 422
{ "error": { "code": "spec_not_approved", "message": "...", "details": { "spec_required": true, "specification_id": null } } }
```
