# MariaDB/MySQL на этом сервере: администратор входит через сокет.
run_sql() { mysql; }
mysql -e 'SELECT 1' >/dev/null || { echo "Не смог войти в базу от root"; exit 1; }
