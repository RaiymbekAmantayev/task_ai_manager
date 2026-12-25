-- Phase 5: telegram, conversations, notifications

CREATE TABLE conversations (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  channel    text NOT NULL DEFAULT 'TELEGRAM',
  user_id    uuid NOT NULL REFERENCES users(id),
  chat_id    bigint NULL,
  kind       text NOT NULL,
  state      jsonb NOT NULL DEFAULT '{}'::jsonb,
  status     text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','COMPLETED','CANCELLED','EXPIRED')),
  expires_at timestamptz NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE TRIGGER trg_conversations_updated BEFORE UPDATE ON conversations FOR EACH ROW EXECUTE FUNCTION set_updated_at();
CREATE UNIQUE INDEX ux_conversations_active ON conversations (user_id, channel) WHERE status = 'ACTIVE';

CREATE TABLE messages (
  id                  uuid PRIMARY KEY DEFAULT uuidv7(),
  conversation_id     uuid NOT NULL REFERENCES conversations(id),
  direction           text NOT NULL CHECK (direction IN ('IN','OUT')),
  telegram_message_id bigint NULL,
  text_redacted       text NOT NULL,
  created_at          timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE telegram_state (
  id          int PRIMARY KEY DEFAULT 1 CHECK (id = 1),
  next_offset bigint NOT NULL DEFAULT 0,
  updated_at  timestamptz NOT NULL DEFAULT now()
);
INSERT INTO telegram_state (id, next_offset) VALUES (1, 0);

CREATE TABLE telegram_updates (
  update_id        bigint PRIMARY KEY,
  telegram_user_id bigint NULL,
  kind             text NOT NULL,
  status           text NOT NULL DEFAULT 'RECEIVED' CHECK (status IN ('RECEIVED','PROCESSED','IGNORED','FAILED')),
  error            text NULL,
  received_at      timestamptz NOT NULL DEFAULT now(),
  processed_at     timestamptz NULL
);

CREATE TABLE telegram_callbacks (
  id         text PRIMARY KEY,
  user_id    uuid NOT NULL REFERENCES users(id),
  action     text NOT NULL,
  payload    jsonb NOT NULL DEFAULT '{}'::jsonb,
  single_use boolean NOT NULL DEFAULT true,
  expires_at timestamptz NOT NULL,
  used_at    timestamptz NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE notifications (
  id              uuid PRIMARY KEY DEFAULT uuidv7(),
  user_id         uuid NOT NULL REFERENCES users(id),
  event_type      text NOT NULL,
  channel         text NOT NULL DEFAULT 'TELEGRAM' CHECK (channel IN ('TELEGRAM','DASHBOARD')),
  title           text NOT NULL,
  body            text NOT NULL DEFAULT '',
  link_url        text NULL,
  dedup_key       text NOT NULL UNIQUE,
  status          text NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING','SENT','FAILED','SKIPPED')),
  attempts        int NOT NULL DEFAULT 0,
  next_attempt_at timestamptz NOT NULL DEFAULT now(),
  last_error      text NULL,
  sent_at         timestamptz NULL,
  read_at         timestamptz NULL,
  created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_notifications_pending ON notifications (next_attempt_at) WHERE status = 'PENDING';
CREATE INDEX ix_notifications_user ON notifications (user_id, created_at DESC);

CREATE TABLE notification_preferences (
  user_id    uuid NOT NULL REFERENCES users(id),
  event_type text NOT NULL,
  channel    text NOT NULL,
  enabled    boolean NOT NULL,
  PRIMARY KEY (user_id, event_type, channel)
);
