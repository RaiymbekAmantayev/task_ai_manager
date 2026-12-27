-- Invitation links no longer expire (expires_at NULL = no limit). They stay single-use and can be revoked.
ALTER TABLE user_invitations ALTER COLUMN expires_at DROP NOT NULL;
UPDATE user_invitations SET expires_at = NULL WHERE redeemed_at IS NULL AND revoked_at IS NULL;
