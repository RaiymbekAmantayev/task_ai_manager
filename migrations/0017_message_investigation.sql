-- Questions about a concrete case in chat: the AI reads the deal and answers.
INSERT INTO ai_operation_routes (operation, default_tier, escalation_allowed, default_priority, max_output_tokens) VALUES
  ('MESSAGE_INVESTIGATION', 'STANDARD', false, 'P2', 2000)
ON CONFLICT (operation) DO NOTHING;
