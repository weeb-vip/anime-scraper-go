DROP TRIGGER IF EXISTS work_url_slug_trigger ON "work";
DROP FUNCTION IF EXISTS work_assign_url_slug();
ALTER TABLE "work" DROP COLUMN IF EXISTS "title_romaji";
