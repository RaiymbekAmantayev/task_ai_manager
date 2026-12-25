#!/bin/sh
# Daily logical backup of the application database.
# Runs inside the "backup" container (postgres:18-alpine). Connection settings come from PG* env vars.
set -eu

KEEP_DAYS="${BACKUP_KEEP_DAYS:-14}"
INTERVAL="${BACKUP_INTERVAL_SECONDS:-86400}"
DIR=/backups

mkdir -p "$DIR"
umask 077

while true; do
  ts="$(date -u +%Y%m%dT%H%M%SZ)"
  file="$DIR/pam-$ts.dump"
  if pg_dump --format=custom --no-owner --file="$file.tmp"; then
    mv "$file.tmp" "$file"
    echo "backup ok: $file ($(du -h "$file" | cut -f1))"
    psql -v ON_ERROR_STOP=1 -q -c "INSERT INTO system_settings (key, value, updated_at)
      VALUES ('backup.last_success', to_jsonb('$ts'::text), now())
      ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = now();" || echo "warning: could not record backup status"
    find "$DIR" -name 'pam-*.dump' -type f -mtime +"$KEEP_DAYS" -delete
  else
    rm -f "$file.tmp"
    echo "backup FAILED at $ts" >&2
  fi
  sleep "$INTERVAL"
done
