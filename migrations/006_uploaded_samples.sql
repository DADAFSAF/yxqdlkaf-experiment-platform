BEGIN;

ALTER TABLE artifacts ADD COLUMN upload_project_id text
    CHECK (upload_project_id IS NULL OR (upload_key IS NOT NULL AND upload_project_id <> ''));
CREATE INDEX artifacts_uploaded_samples ON artifacts
    (upload_project_id, published_at DESC, file_id DESC, version DESC)
    WHERE upload_project_id IS NOT NULL;

COMMIT;
