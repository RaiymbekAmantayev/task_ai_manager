-- Photos and screenshots sent to the bot are read once and turned into text.
INSERT INTO ai_operation_routes (operation, default_tier, escalation_allowed, default_priority, max_output_tokens) VALUES
  ('MESSAGE_IMAGE', 'STANDARD', false, 'P2', 1500)
ON CONFLICT (operation) DO NOTHING;
