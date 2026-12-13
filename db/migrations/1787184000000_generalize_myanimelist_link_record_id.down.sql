DROP INDEX IF EXISTS "IDX_myanimelist_link_type_record";
DROP INDEX IF EXISTS "IDX_myanimelist_link_link";
ALTER TABLE "myanimelist_link" DROP COLUMN IF EXISTS "record_id";
