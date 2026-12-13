DROP INDEX IF EXISTS "IDX_anime_source_work_id";
ALTER TABLE "anime" DROP COLUMN IF EXISTS "source_work_id";
DROP TABLE IF EXISTS "work";
