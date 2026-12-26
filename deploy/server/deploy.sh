#!/bin/bash
# Installed once to /opt/pam/bin/deploy.sh (owned by root). The CI key can run only this script:
# it reads a .tar.gz from stdin (image.tar, docker-compose.yml, docker-compose.prod.yml, backup.sh),
# starts the new version and returns to the previous one if the app does not become ready.
# Database migrations are forward-only and are not undone by a rollback.
set -euo pipefail
umask 022
APP=/opt/pam
FILES="docker-compose.yml docker-compose.prod.yml"

exec 9>/run/pam-deploy.lock
flock -n 9 || { echo "another deploy is running" >&2; exit 1; }

tmp=$(mktemp -d /var/tmp/pam-deploy.XXXXXX)
trap 'rm -rf "$tmp"' EXIT
tar -xzf - -C "$tmp" --no-same-owner
for f in image.tar backup.sh $FILES; do
  [ -f "$tmp/$f" ] && [ ! -L "$tmp/$f" ] || { echo "bundle is missing $f" >&2; exit 1; }
done

cd "$APP"
[ -f .env ] || { echo "$APP/.env is missing" >&2; exit 1; }

had_previous=0
if docker image inspect pam-app:latest >/dev/null 2>&1; then
  docker tag pam-app:latest pam-app:previous
  had_previous=1
fi
rm -rf .previous && mkdir .previous
for f in $FILES; do [ -f "$f" ] && cp "$f" .previous/; done

docker load -i "$tmp/image.tar"
for f in $FILES; do install -m 644 "$tmp/$f" "$f"; done
backup_changed=0
cmp -s "$tmp/backup.sh" deploy/backup.sh || backup_changed=1
install -D -m 644 "$tmp/backup.sh" deploy/backup.sh

ready() {
  for _ in $(seq 1 60); do
    curl -fsS -m 3 http://127.0.0.1:8080/readyz >/dev/null 2>&1 && return 0
    sleep 2
  done
  return 1
}

if docker compose up -d --no-build --remove-orphans && ready; then
  [ "$backup_changed" = 1 ] && docker compose up -d --no-build --force-recreate backup
  docker image prune -f >/dev/null
  echo "deploy ok"
  exit 0
fi

echo "new version is not ready, last log lines:" >&2
docker compose logs --tail=40 app >&2 || true
if [ "$had_previous" = 1 ]; then
  docker tag pam-app:previous pam-app:latest
  cp .previous/* . 2>/dev/null || true
  docker compose up -d --no-build --remove-orphans
  ready && echo "rolled back to the previous version" >&2
fi
exit 1
