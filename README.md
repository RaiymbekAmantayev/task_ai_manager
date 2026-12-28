# Personal AI Development Manager

Персональная платформа управления разработкой. Запрос заказчика превращается в **ТЗ, утверждённое заказчиком**, затем идут разработка, проверка и регистрация изменений. Есть расследование инцидентов (amoCRM, HH.ru) и необязательный AI-слой с жёстким бюджетом $50 в месяц.

Главное правило системы: задачи типов BUG, FEATURE и IMPROVEMENT нельзя взять в работу (READY / IN_PROGRESS), пока заказчик не утвердил ТЗ. Утвердить может только контакт заказчика с правом согласования. Владелец системы (OWNER) сделать это за заказчика не может. Утверждённая версия фиксируется SHA-256 и не меняется.

## Возможности

- **Задачи:** Kanban, статусы с проверкой переходов, чек-листы, зависимости, комментарии, история, поиск дубликатов, аварийная авторизация для инцидентов.
- **Требования и ТЗ:** обращения заказчиков, требования с историей версий, уточняющие вопросы, шаблоны разделов, версии ТЗ, diff, внутренний review.
- **Согласование заказчиком:** ссылка на публичную страницу, кнопки в Telegram или Dashboard. Подтверждение личности кодом из Telegram, журнал доказательств.
- **Расследования:** read-only сбор данных из amoCRM / HH / Mock, загрузка логов с маскированием секретов, единый timeline, корреляция по идентификаторам, факты и гипотезы со ссылками на доказательства, отчёт в Markdown и JSON.
- **Изменения и approvals:** журнал изменений, технические approvals с привязкой к хэшу payload, DevOps-команды из allowlist через read-only docker-socket-proxy.
- **AI (опционально):** Claude через Anthropic API. Очередь, кэш, эскалация STANDARD → COMPLEX, circuit breaker, бюджет с резервированием (месяц, день, пользователь, проект; пороги 50/70/80/90/100%). Без AI система работает полностью (Fallback Mode).
- **Переписки (только OWNER):** журнал всех диалогов с ботом — сотрудники, клиенты, незнакомцы. Видно, что ответил бот и AI; можно ответить клиенту прямо из Dashboard. Одноразовые коды, ссылки входа и токены приглашений в журнале маскируются.
- **Сервисы и AI-ответы клиентам:** OWNER добавляет сервисы, с которыми работает компания, и материалы о них (текст или файлы .txt/.md/.csv/.html). AI изучает материалы (обзор, частые вопросы, пробелы) и отвечает клиентам в Telegram строго по ним. Вопросы без ответа, про оплату, договор или жалобы передаются OWNER. Режимы: выключено / сотрудникам и известным клиентам / всем; ответ сразу или черновик на проверку; дневной лимит ответов на чат.
- **Свободные сообщения в Telegram:** AI определяет, задача это или вопрос, и предлагает проект, тип, приоритет, систему, записи базы знаний и файлы кода. Задача создаётся только после кнопки. Заказчик (контакт с Telegram ID) получает заявку в проекте своего клиента, без внутренних деталей.
- **Расследование по базам серверов:** по вопросу о случае бот читает записи из баз Telegram-бота и кабинета преподавателя по SSH-ключу системы. Только SELECT перечисленных колонок, без телефонов и паролей. Скрипт для сервера выдаёт `server server-db-add --project KEY --kind ltcbot|attendance --host HOST`. Решённый случай записывается закрытой задачей одной кнопкой.
- **Свои роли:** OWNER добавляет роли в «Пользователи» → «Роли»: название, основа (автор обращений, наблюдатель, разработчик) и права.
- **База знаний из файлов:** `.md` из корня (кроме `README.md`, `CLAUDE.md` и подобных) и из папок `docs/` и `docs/ai/` подключённых репозиториев и папок на серверах попадают в базу знаний проекта. Источники обновляются сами каждые 5 часов или кнопкой «Обновить сейчас». Пароли и токены маскируются, запись удалённого файла помечается устаревшей.
- **Фото и скриншоты в Telegram:** AI один раз читает картинку и переводит её в текст. До 3 картинок на сообщение, 20 в день на сотрудника и 5 на заказчика, не больше 1280 px. Видео и голосовые не принимаются.
- **Хранение скриншотов:** сохраняются только вместе с задачей. Пока задача открыта, они видны на её странице; после закрытия или отмены лежат в архиве 10 дней и удаляются.
- **Безопасность:** вход по коду из Telegram, сессии в HttpOnly-cookie и CSRF, RBAC с правами по проектам, шифрование секретов AES-256-GCM, неизменяемый аудит с hash-цепочкой.

## Быстрый старт (Docker Compose)

Нужны Docker и Docker Compose v2.

```bash
git clone https://github.com/RaiymbekAmantayev/task_ai_manager.git
cd task_ai_manager
cp .env.example .env
```

Заполните `.env`:

| Переменная | Как получить |
|---|---|
| `POSTGRES_PASSWORD` | `openssl rand -hex 24` |
| `APP_ENCRYPTION_KEY` | `openssl rand -base64 32` (сохраните копию: без ключа сохранённые токены не расшифровать) |
| `TELEGRAM_BOT_TOKEN` | токен бота от @BotFather |
| `APP_BASE_URL` | адрес, по которому открывается Dashboard, например `https://pm.example.com` |

Запуск:

```bash
docker compose up -d --build
```

Миграции применяются автоматически при старте.

### Назначить себя владельцем

1. Напишите боту `/start`. Пока вы не зарегистрированы, бот ответит вашим числовым Telegram ID.
2. Укажите его в `.env`: `OWNER_TELEGRAM_ID=123456789`.
3. Перезапустите приложение: `docker compose up -d app`. OWNER создастся автоматически.

### Войти в Dashboard

- Отправьте боту `/login`: он пришлёт одноразовую ссылку.
- Или на странице входа укажите свой @username или ID: код придёт в Telegram.
- Или из консоли сервера: `docker compose exec app /app/server login-link`.

### Подключить AI позже

В `.env`:

```
AI_ENABLED=true
AI_PROVIDER=anthropic
ANTHROPIC_API_KEY=<ключ из console.anthropic.com>
```

Затем `docker compose up -d app`. Лимит по умолчанию — $50 в месяц. Поднять его выше может только OWNER, с явным подтверждением в разделе «AI и бюджет».

Для проверки без затрат подходит `AI_PROVIDER=mock`: детерминированный тестовый провайдер, ответы помечены как MOCK.

Цены моделей хранятся в базе и редактируются в разделе «AI и бюджет → Модели и цены». Сверьте их с актуальным прайсом Anthropic.

### HTTPS

Для работы на домене раскомментируйте TLS-блок в [deploy/nginx.conf](deploy/nginx.conf) и порт 443 в [docker-compose.yml](docker-compose.yml). Положите сертификаты в `deploy/certs/` и укажите `APP_BASE_URL=https://...`. Cookie сессии станут `Secure` автоматически.

### Продакшен и CI/CD

Каждый push в `master` запускает [.github/workflows/ci-cd.yml](.github/workflows/ci-cd.yml): тесты и сборка дашборда, затем сборка образа и передача его на сервер по SSH. Pull request проходит только тесты. На самом сервере ничего не компилируется.

На сервере проект лежит в `/opt/pam`. Используется [docker-compose.prod.yml](docker-compose.prod.yml): лимиты памяти, без контейнера nginx, приложение слушает `127.0.0.1:8080`. TLS и проксирование делает nginx сервера по [deploy/server/nginx-host.conf](deploy/server/nginx-host.conf).

Первичная подготовка сервера (AlmaLinux/RHEL 8+):

1. `sudo bash deploy/server/setup.sh "<публичный ключ деплоя>"` ставит Docker, пользователя `pam-deploy` и `/opt/pam/bin/deploy.sh`.
2. Положить `/opt/pam/.env` (права 600) с `COMPOSE_FILE=docker-compose.yml:docker-compose.prod.yml` и `APP_BASE_URL=https://<домен>`.
3. Получить сертификат certbot и установить виртуальный хост, заменив `__DOMAIN__`.

Секреты репозитория: `DEPLOY_SSH_KEY` (приватный ключ деплоя), `DEPLOY_HOST`, `DEPLOY_KNOWN_HOSTS` (вывод `ssh-keyscan -t ed25519 <адрес>`). Ключ может запустить на сервере только `deploy.sh`, но тот принимает compose-файлы, поэтому право на push в `master` равно правам root на сервере.

Если новая версия не стала готова за 2 минуты, `deploy.sh` возвращает предыдущую. Миграции базы назад не откатываются. Изменения `deploy.sh` и конфига nginx CI не применяет: их нужно ставить вручную.

### Бэкапы

Контейнер `backup` раз в сутки делает `pg_dump` в `./backups/` и хранит копии 14 дней. Время последнего успешного бэкапа видно на странице «Система».

Восстановление:

```bash
docker compose exec -T postgres pg_restore -U pam -d pam --clean --if-exists < backups/pam-<дата>.dump
```

## Разработка

Нужны Go 1.27+, Node 22+ и PostgreSQL 18 (нужен `uuidv7()`).

```bash
# база для разработки
docker run -d --name pam-dev-postgres -p 5433:5432 -e POSTGRES_USER=pam -e POSTGRES_PASSWORD=pam_dev_password -e POSTGRES_DB=pam postgres:18-alpine

# сервер (переменные — см. .env.example)
export DATABASE_URL='postgres://pam:pam_dev_password@localhost:5433/pam?sslmode=disable'
export APP_ENCRYPTION_KEY=$(openssl rand -base64 32)
go run ./cmd/server serve

# dashboard с hot reload (проксирует /api на :8080)
cd web/dashboard && npm install && npm run dev
```

Тесты (интеграционным нужна PostgreSQL):

```bash
TEST_DATABASE_URL='postgres://pam:pam_dev_password@localhost:5433/pam?sslmode=disable' go test -timeout 300s ./...
cd web/dashboard && npm run build   # проверка типов TypeScript и сборка
```

Команды сервера: `serve`, `migrate`, `bootstrap-owner`, `login-link`, `create-invite`, `check-telegram`, `version` (`server help`).

## Структура

```
cmd/server/            точка входа, CLI-команды
internal/platform/     config, database, crypto, redaction, logging, jobs, http-утилиты
internal/<module>/     audit, permissions, users, auth, secrets, projects, notifications, tasks,
                       customers, requirements, specifications, customerapproval, connectors,
                       investigations, approvals, changes, devops, knowledge, intelligence, ai
internal/api/          REST API v1 (chi)
internal/telegram/     Telegram-бот (long polling)
migrations/            SQL-миграции (встроены в бинарник)
web/dashboard/         React + TypeScript + Vite
deploy/                nginx, скрипт бэкапа
docs/                  архитектура, БД, безопасность, API, план, риски, открытые вопросы
```

## Документы

| Документ | Содержание |
|---|---|
| [tz.md](tz.md) | Исходное техническое задание (v5.0) |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | Архитектура, модули, ключевые решения |
| [docs/DATABASE_DESIGN.md](docs/DATABASE_DESIGN.md) | Схема PostgreSQL, неизменяемость, миграции |
| [docs/SECURITY_DESIGN.md](docs/SECURITY_DESIGN.md) | Угрозы, аутентификация, RBAC, секреты, безопасность AI |
| [docs/API_SPECIFICATION.md](docs/API_SPECIFICATION.md) | REST API v1 |
| [docs/IMPLEMENTATION_PLAN.md](docs/IMPLEMENTATION_PLAN.md) | Фазы, Definition of Done, критерии MVP |
| [docs/OPEN_QUESTIONS.md](docs/OPEN_QUESTIONS.md) | Открытые вопросы и принятые значения по умолчанию |
| [docs/RISK_REGISTER.md](docs/RISK_REGISTER.md) | Реестр рисков |
| [CHANGE_LOG.md](CHANGE_LOG.md) | Журнал изменений |
