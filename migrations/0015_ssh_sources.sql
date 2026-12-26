-- Source code read from a server over read-only SFTP (provider SSH).
ALTER TABLE repositories DROP CONSTRAINT repositories_provider_check;
ALTER TABLE repositories ADD CONSTRAINT repositories_provider_check
  CHECK (provider IN ('GITHUB','GITLAB','BITBUCKET','GENERIC_GIT','LOCAL','SSH'));
-- Public half of the key the system generated (installed by the owner on the server) and the pinned server key.
ALTER TABLE repositories ADD COLUMN ssh_public_key text NULL;
ALTER TABLE repositories ADD COLUMN ssh_host_key text NULL;
