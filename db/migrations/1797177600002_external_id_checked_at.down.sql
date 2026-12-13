DROP INDEX IF EXISTS "external_id_source_checked";
ALTER TABLE "external_id" DROP COLUMN IF EXISTS "checked_at";
