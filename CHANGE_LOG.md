# CHANGE LOG (временный)

Временный журнал изменений по §33 ТЗ («до реализации Change Manager использовать временный Markdown change log»).
Каждая запись связана с Task ID. В Phase 11 записи импортируются в Change Manager.

Формат: `CHG-NNNN | Task ID | Дата | Тип | Описание | Файлы | Тесты | Статус`

---

## CHG-0001 — Phase 0: Architecture Review

- **Task ID:** TASK-P0-001
- **Дата:** 2026-12-24
- **Тип:** DOCUMENTATION_CHANGE
- **Автор:** Claude Code (по запросу OWNER)
- **Причина:** §31 Phase 0 и §33 ТЗ: перед реализацией выполнить только архитектурный обзор.
- **Описание:** созданы архитектурные документы Phase 0. Код не создавался.
- **Файлы:**
  - `docs/ARCHITECTURE.md` (новый)
  - `docs/DATABASE_DESIGN.md` (новый)
  - `docs/SECURITY_DESIGN.md` (новый)
  - `docs/API_SPECIFICATION.md` (новый)
  - `docs/IMPLEMENTATION_PLAN.md` (новый)
  - `docs/OPEN_QUESTIONS.md` (новый)
  - `docs/RISK_REGISTER.md` (новый)
  - `CHANGE_LOG.md` (новый)
  - `README.md` (новый)
- **Тесты:** не применимо: только документация, код не менялся.
- **Риск:** LOW
- **Статус:** COMPLETED. Ожидает утверждения OWNER и ответов на открытые вопросы (`docs/OPEN_QUESTIONS.md`).

---

## CHG-0002 — Phases 1–16: реализация MVP

- **Task ID:** TASK-P1-16-001
- **Дата:** 2026-12-25
- **Тип:** CODE_CHANGE, DATABASE_CHANGE, API_CHANGE, DEVOPS_CHANGE
- **Автор:** Claude Code (по запросу OWNER: «реализуй всё сам»)
- **Причина:** реализация ТЗ v5.0. На открытые вопросы (`docs/OPEN_QUESTIONS.md`) приняты значения по умолчанию.
- **Описание:**
  - Go modular monolith: платформа (config, БД, шифрование AES-256-GCM, redaction, jobs, аудит с hash-цепочкой), RBAC, пользователи и приглашения, вход через Telegram, проекты, задачи, заказчики, требования, ТЗ с версиями и фиксацией SHA-256, согласование заказчиком (ссылка, Telegram, Dashboard), коннекторы amoCRM / HH / Mock (read-only), расследования, технические approvals, журнал изменений, DevOps allowlist, база знаний, анализ кода, AI-слой (Anthropic + Mock, бюджет, очередь, эскалация, circuit breaker).
  - REST API v1, Telegram-бот (long polling), React-dashboard.
  - 12 SQL-миграций (PostgreSQL 18), Dockerfile, docker-compose (nginx, app, postgres, docker-socket-proxy, backup).
- **Отклонения от архитектурных документов (осознанные):**
  - Вместо sqlc и goose: SQL вручную (pgx) и встроенный раннер миграций. Меньше генерации, миграции встроены в бинарник.
  - Пагинация limit/offset вместо курсорной.
  - Dashboard на чистом CSS вместо Mantine (меньше зависимостей).
  - `DELETE /tasks/{id}` отменяет задачу (CANCELLED), физического удаления нет.
  - AI-провайдер — один структурированный метод `Complete` вместо отдельных AnalyzeTask и т. п. Операции задаются схемами ответа.
  - Режимы AI: circuit OPEN → AI_UNAVAILABLE, HALF_OPEN → FALLBACK_MODE; `fallback_mode=true` при любом режиме, кроме AI_AVAILABLE.
  - Состояние «жду комментарий заказчика» в Telegram хранится в памяти процесса: после перезапуска диалог нужно начать заново.
  - Нет вложений к задачам, редактирования и удаления комментариев (журнал только дописывается).
  - Список внешних систем коннекторов статический (AMOCRM, HH, MOCK).
  - RECORDED_EXTERNAL (внешнее согласование с доказательством) выключено по умолчанию, включает OWNER на странице «Система».
- **Тесты:** `go test ./...`: интеграционные сценарии (обращение → ТЗ → согласование заказчиком → разблокировка задачи; расследование: timeline, корреляция, отчёт; AI: выключен, очередь, бюджет, эскалация, пороги), миграции, шифрование, redaction, домен задач, анализ кода. `npm run build`: проверка типов dashboard. Smoke-тест бинарника с mock-AI.
- **Риск:** MEDIUM (первая версия; перед боевым использованием нужны HTTPS и ротация токена бота).
- **Статус:** COMPLETED.
