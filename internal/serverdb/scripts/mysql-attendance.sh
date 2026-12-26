# MySQL кабинета работает в Docker; пароль администратора берётся внутри контейнера.
DB_CONTAINER=$SERVICE-mysql
run_sql() { docker exec -i "$DB_CONTAINER" sh -c 'MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot'; }
echo 'SELECT 1' | run_sql >/dev/null || { echo "Не смог войти в базу в контейнере $DB_CONTAINER"; exit 1; }
