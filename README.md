# Personal AI Development Manager

Персональная платформа управления разработкой: путь от запроса заказчика к **утверждённому заказчиком ТЗ**, далее разработка, проверка и регистрация изменений. Плюс расследование инцидентов (amoCRM, HH.ru) и опциональный AI-слой с жёстким бюджетом $50 в месяц.

**Текущий статус:** Phase 0 — Architecture Review. Кода пока нет: реализация начинается после утверждения архитектуры.

## Документы

| Документ | Содержание |
|---|---|
| [tz.md](tz.md) | Исходное техническое задание (Master Technical Specification v5.0) |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Архитектура modular monolith, модули, потоки, ключевые решения (ADR) |
| [docs/DATABASE_DESIGN.md](docs/DATABASE_DESIGN.md) | Схема PostgreSQL, ограничения, неизменяемость, порядок миграций |
| [docs/SECURITY_DESIGN.md](docs/SECURITY_DESIGN.md) | Модель угроз, аутентификация, RBAC, секреты, redaction, безопасность AI |
| [docs/API_SPECIFICATION.md](docs/API_SPECIFICATION.md) | REST API v1: эндпоинты, права, ошибки, соглашения |
| [docs/IMPLEMENTATION_PLAN.md](docs/IMPLEMENTATION_PLAN.md) | Фазы 1–16, Definition of Done, соответствие критериям MVP |
| [docs/OPEN_QUESTIONS.md](docs/OPEN_QUESTIONS.md) | Открытые вопросы к OWNER, значения по умолчанию |
| [docs/RISK_REGISTER.md](docs/RISK_REGISTER.md) | Реестр рисков |
| [CHANGE_LOG.md](CHANGE_LOG.md) | Временный журнал изменений (до Change Manager) |

## Стек (план)

Go (chi, pgx, sqlc, goose) · PostgreSQL · React + TypeScript + Vite · Telegram Bot API (long polling) · Docker Compose + Nginx на личном VPS.
