-- Support: Telegram correspondence log (OWNER sees every chat) and the services knowledge base
-- the AI uses to answer customer questions.

CREATE TABLE telegram_chats (
  chat_id          bigint PRIMARY KEY,
  telegram_user_id bigint NULL,
  username         text NULL,
  display_name     text NOT NULL DEFAULT '',
  user_id          uuid NULL REFERENCES users(id),
  contact_id       uuid NULL REFERENCES customer_contacts(id),
  last_message_at  timestamptz NOT NULL DEFAULT now(),
  last_text        text NOT NULL DEFAULT '',
  last_direction   text NOT NULL DEFAULT 'IN' CHECK (last_direction IN ('IN','OUT')),
  needs_reply      boolean NOT NULL DEFAULT false,
  owner_read_at    timestamptz NULL,
  created_at       timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_telegram_chats_last ON telegram_chats (last_message_at DESC);

CREATE TABLE telegram_messages (
  id                  bigserial PRIMARY KEY,
  chat_id             bigint NOT NULL REFERENCES telegram_chats(chat_id),
  direction           text NOT NULL CHECK (direction IN ('IN','OUT')),
  sender              text NOT NULL CHECK (sender IN ('USER','BOT','AI','OWNER')),
  status              text NOT NULL DEFAULT 'SENT' CHECK (status IN ('SENT','DRAFT','DISCARDED','FAILED')),
  text                text NOT NULL,
  sent_by             uuid NULL REFERENCES users(id),
  ai_run_id           uuid NULL REFERENCES ai_runs(id),
  telegram_message_id bigint NULL,
  created_at          timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_telegram_messages_chat ON telegram_messages (chat_id, id DESC);
CREATE INDEX ix_telegram_messages_ai_day ON telegram_messages (chat_id, created_at) WHERE sender = 'AI';

CREATE TABLE support_services (
  id             uuid PRIMARY KEY DEFAULT uuidv7(),
  name           text NOT NULL,
  summary        text NOT NULL DEFAULT '',
  website        text NULL,
  status         text NOT NULL DEFAULT 'ACTIVE' CHECK (status IN ('ACTIVE','ARCHIVED')),
  ai_overview    text NULL,
  ai_gaps        jsonb NOT NULL DEFAULT '[]'::jsonb,
  ai_studied_at  timestamptz NULL,
  ai_study_status text NULL CHECK (ai_study_status IN ('RUNNING','DONE','FAILED')),
  ai_study_error text NULL,
  ai_run_id      uuid NULL REFERENCES ai_runs(id),
  created_by     uuid NULL REFERENCES users(id),
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX ux_support_services_name ON support_services (lower(name)) WHERE status = 'ACTIVE';
CREATE TRIGGER trg_support_services_updated BEFORE UPDATE ON support_services FOR EACH ROW EXECUTE FUNCTION set_updated_at();

CREATE TABLE support_documents (
  id          uuid PRIMARY KEY DEFAULT uuidv7(),
  service_id  uuid NOT NULL REFERENCES support_services(id) ON DELETE CASCADE,
  title       text NOT NULL,
  content     text NOT NULL,
  source      text NULL,
  created_by  uuid NULL REFERENCES users(id),
  created_at  timestamptz NOT NULL DEFAULT now(),
  updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX ix_support_documents_service ON support_documents (service_id);
CREATE TRIGGER trg_support_documents_updated BEFORE UPDATE ON support_documents FOR EACH ROW EXECUTE FUNCTION set_updated_at();

-- Documents are split into chunks for retrieval (full-text search, russian + english).
CREATE TABLE support_chunks (
  id          bigserial PRIMARY KEY,
  document_id uuid NOT NULL REFERENCES support_documents(id) ON DELETE CASCADE,
  service_id  uuid NOT NULL REFERENCES support_services(id) ON DELETE CASCADE,
  position    int NOT NULL,
  content     text NOT NULL,
  search      tsvector GENERATED ALWAYS AS (
                to_tsvector('russian', content) || to_tsvector('english', content)
              ) STORED
);
CREATE INDEX ix_support_chunks_search ON support_chunks USING gin (search);
CREATE INDEX ix_support_chunks_doc ON support_chunks (document_id, position);

INSERT INTO ai_operation_routes (operation, default_tier, escalation_allowed, default_priority, max_output_tokens) VALUES
  ('CUSTOMER_SUPPORT', 'STANDARD', false, 'P2', 1200),
  ('SERVICE_STUDY', 'STANDARD', false, 'P2', 6000)
ON CONFLICT (operation) DO NOTHING;

INSERT INTO system_settings (key, value) VALUES
  ('support.mode', '"CONTACTS"'::jsonb),
  ('support.auto_answer', 'true'::jsonb),
  ('support.daily_limit_per_chat', '20'::jsonb)
ON CONFLICT (key) DO NOTHING;
