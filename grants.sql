REVOKE CREATE ON SCHEMA public FROM PUBLIC;
GRANT USAGE ON SCHEMA public TO charger_api, charger_backup;
GRANT SELECT, INSERT, UPDATE ON devices,vehicles,recordings TO charger_api;
GRANT SELECT, INSERT ON parts,measurements TO charger_api;
GRANT SELECT, INSERT, DELETE ON invites TO charger_api;
GRANT USAGE ON SEQUENCE changes TO charger_api;
GRANT SELECT ON ALL TABLES IN SCHEMA public TO charger_backup;
GRANT SELECT ON ALL SEQUENCES IN SCHEMA public TO charger_backup;
