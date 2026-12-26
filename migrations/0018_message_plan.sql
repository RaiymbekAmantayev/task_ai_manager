-- Before a task is accepted the AI studies the affected systems and drafts a short specification.
INSERT INTO ai_operation_routes (operation, default_tier, escalation_allowed, default_priority, max_output_tokens) VALUES
  ('MESSAGE_PLAN', 'STANDARD', false, 'P2', 4000)
ON CONFLICT (operation) DO NOTHING;
