#!/bin/bash
# One-time server preparation for AlmaLinux/RHEL 8+. Run as root from a directory containing deploy.sh:
#   sudo bash setup.sh "ssh-ed25519 AAAA... ci-deploy"
# Safe to run again. It does not touch existing sites, databases or services.
set -euo pipefail
PUBKEY=${1:?public key of the CI deploy user is required}
HERE=$(cd "$(dirname "$0")" && pwd)

if ! command -v docker >/dev/null; then
  dnf -y -q install dnf-plugins-core
  dnf config-manager --add-repo https://download.docker.com/linux/centos/docker-ce.repo
  dnf -y -q --setopt=install_weak_deps=False install docker-ce docker-ce-cli containerd.io docker-compose-plugin
fi
systemctl enable --now docker

install -d -m 755 /opt/pam /opt/pam/bin /opt/pam/deploy
install -d -m 700 /opt/pam/backups
install -m 755 "$HERE/deploy.sh" /opt/pam/bin/deploy.sh

id pam-deploy >/dev/null 2>&1 || useradd --create-home --shell /bin/bash pam-deploy
install -d -m 700 -o pam-deploy -g pam-deploy /home/pam-deploy/.ssh
echo "restrict,command=\"sudo -n /opt/pam/bin/deploy.sh\" $PUBKEY" > /home/pam-deploy/.ssh/authorized_keys
chown pam-deploy:pam-deploy /home/pam-deploy/.ssh/authorized_keys
chmod 600 /home/pam-deploy/.ssh/authorized_keys
restorecon -R /home/pam-deploy/.ssh 2>/dev/null || true

echo 'pam-deploy ALL=(root) NOPASSWD: /opt/pam/bin/deploy.sh ""' > /etc/sudoers.d/pam-deploy
chmod 440 /etc/sudoers.d/pam-deploy
visudo -cf /etc/sudoers.d/pam-deploy
echo "server is ready"
