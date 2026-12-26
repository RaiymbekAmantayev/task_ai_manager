-- Free-form Telegram messages: AI decides whether it is a task and where it belongs.
INSERT INTO ai_operation_routes (operation, default_tier, escalation_allowed, default_priority, max_output_tokens) VALUES
  ('MESSAGE_INTAKE', 'STANDARD', false, 'P2', 1500)
ON CONFLICT (operation) DO NOTHING;
