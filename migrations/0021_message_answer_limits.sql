-- Russian text takes many tokens: answers were cut off in the middle and lost.
UPDATE ai_operation_routes SET max_output_tokens = 5000 WHERE operation = 'MESSAGE_INVESTIGATION';
UPDATE ai_operation_routes SET max_output_tokens = 3000 WHERE operation = 'MESSAGE_INTAKE';
