// Human-readable Russian labels for the status / type codes the API returns.
// The code itself stays visible in the tooltip, so nothing is lost for technical users.

const L: Record<string, string> = {
  // tasks
  PENDING: "Ожидает", BACKLOG: "Бэклог", READY: "Готова к работе", IN_PROGRESS: "В работе", WAITING_FOR_USER: "Ждёт ответа",
  AI_REVIEW: "Проверка AI", HUMAN_REVIEW: "Проверка человеком", BLOCKED: "Заблокирована", DONE: "Готово", CANCELLED: "Отменено",
  BUG: "Ошибка", FEATURE: "Новая функция", IMPROVEMENT: "Улучшение", TECHNICAL_DEBT: "Техдолг", REFACTOR: "Рефакторинг",
  DEVOPS: "DevOps", INVESTIGATION: "Расследование", DOCUMENTATION: "Документация", MAINTENANCE: "Обслуживание", GENERAL: "Общая",
  RESEARCH: "Исследование", POST_INCIDENT: "После инцидента",
  P1: "P1 · срочно", P2: "P2 · высокий", P3: "P3 · обычный", P4: "P4 · низкий",
  LOW: "Низкий", MEDIUM: "Средний", HIGH: "Высокий", CRITICAL: "Критичный",
  // specs and requests
  DRAFT: "Черновик", ANALYSIS: "Анализ", CLARIFICATION: "Уточнение", INTERNAL_REVIEW: "Внутренняя проверка",
  PENDING_CUSTOMER_APPROVAL: "Ждёт заказчика", CHANGES_REQUESTED: "Нужны правки", APPROVED: "Утверждено", REJECTED: "Отклонено",
  SUPERSEDED: "Заменено новой версией", NEW: "Новое", ANALYZING: "Анализируется", CONVERTED: "Преобразовано в задачу",
  DUPLICATE: "Дубликат", EXPIRED: "Истекло", APPROVED_INTERNALLY: "Утверждено внутри",
  FUNCTIONAL: "Функциональное", NON_FUNCTIONAL: "Нефункциональное", BUSINESS_RULE: "Бизнес-правило", CONSTRAINT: "Ограничение",
  NEEDS_CLARIFICATION: "Нужно уточнение", CONFIRMED: "Подтверждено", CONFLICT: "Противоречие", OBSOLETE: "Устарело",
  // investigations
  INCIDENT: "Инцидент", BUG_INVESTIGATION: "Разбор ошибки", INTEGRATION_FAILURE: "Сбой интеграции", DATA_MISMATCH: "Расхождение данных",
  WORKFLOW_FAILURE: "Сбой процесса", USER_ACTION_REVIEW: "Действия пользователя", API_FAILURE: "Сбой API", HISTORICAL_CASE: "Старый случай",
  CREATED: "Создано", WAITING_FOR_ACCESS: "Ждёт доступа", COLLECTING_DATA: "Сбор данных", DATA_COLLECTION_COMPLETED: "Данные собраны",
  WAITING_FOR_ADDITIONAL_DATA: "Нужны данные", REPORT_READY: "Отчёт готов", ROOT_CAUSE_CONFIRMED: "Причина найдена",
  ROOT_CAUSE_NOT_CONFIRMED: "Причина не подтверждена", CLOSED: "Закрыто", FACT: "Факт", HYPOTHESIS: "Гипотеза",
  // changes and approvals
  PROPOSED: "Предложено", EXECUTING: "Выполняется", COMPLETED: "Выполнено", FAILED: "Ошибка", PARTIALLY_COMPLETED: "Частично выполнено",
  REVERTED: "Откачено", ACCEPTED: "Принято",
  SELF_SERVICE: "Сам пользователь", AI_PREPARE: "AI готовит", AI_EXECUTE: "AI выполняет",
  // users and roles
  OWNER: "Владелец", ADMIN: "Администратор", DEVELOPER: "Разработчик", REPORTER: "Автор обращений", VIEWER: "Наблюдатель",
  SALES: "ОП", MENTOR_LEAD: "Рук. менторов", ACADEMIC: "Учебка", MARKETER: "Маркетолог",
  ACTIVE: "Активен", DEACTIVATED: "Отключён", ARCHIVED: "В архиве", INVITED: "Приглашён", INACTIVE: "Неактивен",
  // AI
  CONNECTED: "Подключён", AI_AVAILABLE: "AI работает", AI_DISABLED: "AI выключен", AI_UNAVAILABLE: "AI недоступен", AI_BUDGET_EXCEEDED: "Бюджет исчерпан",
  FALLBACK_MODE: "Без AI", RESERVED: "Зарезервировано", RUNNING: "Выполняется", SUCCEEDED: "Успешно", REJECTED_BUDGET: "Отказ: бюджет",
  STALE_RESERVATION: "Зависший резерв", WAITING_FALLBACK: "Ждёт AI", HEALTHY: "Работает", DEGRADED: "С перебоями", DOWN: "Не работает",
  UNKNOWN: "Неизвестно", OPEN: "Отключён (сбои)", HALF_OPEN: "Проверка связи", STANDARD: "Стандартная", COMPLEX: "Сложная", RESERVE: "Резерв",
  // support
  STAFF: "Сотрудник", CUSTOMER: "Клиент", SENT: "Отправлено", DISCARDED: "Отклонено",
  // misc
  ERROR: "Ошибка", SUCCESS: "Успешно", DENIED: "Запрещено", UNAUTHENTICATED: "Не вошёл", COMPANY: "Компания", PERSON: "Частное лицо",
  EXACT: "Точно", COLLECTING: "Сбор", WAITING_FOR_CUSTOMER: "Ждёт заказчика", WAITING_CUSTOMER_APPROVAL: "Ждёт заказчика", REVIEW: "Проверка",
};

/** registerLabels adds names that come from the server (roles). */
export function registerLabels(names: Record<string, string>) {
  Object.assign(L, names);
}

/** label returns the Russian name of a code, or the code itself when unknown. */
export function label(code?: string | null): string {
  if (!code) return "";
  return L[code] ?? code;
}

/** Short explanation under each page title (keyed by the first path segment). */
export const pageHints: Record<string, string> = {
  "": "Главное за сегодня: что ждёт вашего решения и с чего начать.",
  projects: "Проекты — это системы, которые вы разрабатываете. В каждом проекте свои задачи, ТЗ, участники и репозитории.",
  tasks: "Все задачи разработки. Задача из обращения заказчика или с привязанным ТЗ начинается только после утверждения ТЗ.",
  requests: "Обращения заказчиков: исходный текст просьбы. Из обращения выделяются требования и готовится ТЗ.",
  specifications: "Технические задания. Черновик → проверка → отправка заказчику → утверждение. Версии сохраняются, изменения видны.",
  "customer-approvals": "ТЗ, отправленные заказчикам на утверждение. Утвердить может только сам заказчик — по ссылке или в Telegram.",
  customers: "Компании и люди, для которых вы работаете. Укажите Telegram ID контакта — тогда бот узнает его и AI сможет ему отвечать.",
  conversations: "Все переписки с ботом: сотрудники, клиенты и незнакомцы. Здесь видно, что ответил AI, и можно ответить самому.",
  services: "Сервисы, с которыми вы работаете. Добавьте описание и документы — AI изучит их и будет отвечать клиентам в Telegram.",
  investigations: "Разбор инцидентов: сбор событий из amoCRM, Hollyhop, HeadHunter и других систем в одну хронологию и поиск причины.",
  connections: "Подключения к внешним системам (amoCRM, Hollyhop, HeadHunter и т. д.) для расследований. Ключи хранятся в зашифрованном виде.",
  knowledge: "Техническая база знаний проектов: архитектура, решения, известные проблемы. AI использует её при анализе задач.",
  repositories: "Репозитории кода проектов. AI анализирует код только для чтения, секреты из файлов не передаются.",
  changes: "Журнал изменений: что меняли в коде, базе и на сервере, кто утвердил и чем закончилось.",
  approvals: "Опасные действия (изменения на сервере, в базе), которые ждут подтверждения человеком.",
  devops: "Состояние сервера и контейнеров, резервные копии. Опасные действия выполняются только после подтверждения.",
  ai: "Сколько потрачено на AI, лимиты, модели и цены. Месячный лимит нельзя превысить.",
  users: "Кто имеет доступ к системе и с какими правами. Новые люди добавляются по приглашению через Telegram.",
  audit: "Журнал всех действий в системе: кто, что и когда сделал. Записи нельзя изменить или удалить.",
  system: "Состояние системы и общие настройки.",
  notifications: "Ваши уведомления. Они же приходят в Telegram.",
};
