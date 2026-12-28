BEGIN;

UPDATE artifacts
SET retained = true
WHERE upload_project_id IS NOT NULL AND upload_key IS NOT NULL
  AND kind IN ('project-script', 'parameter-template') AND schema_version = 'v1'
  AND availability = 'available' AND NOT retained AND expires_at > CURRENT_TIMESTAMP;

COMMIT;
