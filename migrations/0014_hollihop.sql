-- Hollyhop (HolliHop) CRM for education centres: read-only connector via API 2.0.
INSERT INTO external_systems (code, name, connector_kind) VALUES ('HOLLIHOP', 'Hollyhop', 'hollihop')
ON CONFLICT (code) DO NOTHING;
