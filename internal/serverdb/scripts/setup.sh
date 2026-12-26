#!/usr/bin/env bash
# Подготовка чтения базы для расследований в «Personal AI Dev Manager». Запускать от root на самом сервере.
# Создаёт: пользователя pam-db без пароля, пользователя базы pam_ro с правом только SELECT перечисленных
# колонок (без телефонов, паролей и токенов), и разрешает ключу системы запускать только готовый запрос.
# Пароль pam_ro создаётся здесь же и остаётся на сервере. Приложение и его данные не меняются.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "Запустите от root: sudo bash $0"; exit 1; }

SERVICE=__SERVICE__
DB_NAME=__DB_NAME__
APP_DIR=$(systemctl show "$SERVICE" -p WorkingDirectory --value)
[ -n "$APP_DIR" ] && [ -d "$APP_DIR/node_modules/mysql2" ] || { echo "Не нашёл приложение службы $SERVICE (папка: '$APP_DIR')"; exit 1; }
NODE_SRC=$(command -v node || systemctl show "$SERVICE" -p ExecStart --value | sed -n 's/.*path=\([^ ;]*node\) .*/\1/p')
[ -n "$NODE_SRC" ] && [ -x "$NODE_SRC" ] || { echo "Не нашёл node"; exit 1; }
NODE=/opt/pam-db/node

__MYSQL__

id pam-db >/dev/null 2>&1 || useradd -m -s /bin/bash pam-db

# Своя копия библиотеки MySQL, чтобы pam-db не нужен был доступ в папку приложения.
rm -rf /opt/pam-db
mkdir -p /opt/pam-db
cp -rL "$APP_DIR/node_modules" /opt/pam-db/node_modules
cp -L "$NODE_SRC" "$NODE"

cat > /opt/pam-db/lookup.js <<'PAM_LOOKUP'
__LOOKUP__
PAM_LOOKUP
chown -R root:root /opt/pam-db
chmod -R u=rwX,go=rX /opt/pam-db

PASS=$(openssl rand -hex 24)
run_sql <<SQL
__SQL__
SQL

umask 077
printf '{"host":"127.0.0.1","port":__DB_PORT__,"user":"pam_ro","password":"%s","database":"%s"}\n' "$PASS" "$DB_NAME" > /home/pam-db/db.json
chown pam-db:pam-db /home/pam-db/db.json

install -d -m 700 -o pam-db -g pam-db /home/pam-db/.ssh
echo "restrict,command=\"$NODE /opt/pam-db/lookup.js\" __PUBKEY__" > /home/pam-db/.ssh/authorized_keys
chown pam-db:pam-db /home/pam-db/.ssh/authorized_keys
chmod 600 /home/pam-db/.ssh/authorized_keys
if command -v restorecon >/dev/null; then restorecon -R /home/pam-db /opt/pam-db; fi

echo "Проверка..."
if echo '{}' | su pam-db -c "$NODE /opt/pam-db/lookup.js" >/dev/null; then
  echo "OK: база читается только на чтение. Напишите боту вопрос о случае."
else
  echo "ОШИБКА: запрос не прошёл — пришлите этот вывод."; exit 1
fi
if sshd -T 2>/dev/null | grep -qi '^allowusers'; then
  echo "ВНИМАНИЕ: в настройках SSH есть AllowUsers — добавьте туда pam-db, иначе система не подключится."
fi
