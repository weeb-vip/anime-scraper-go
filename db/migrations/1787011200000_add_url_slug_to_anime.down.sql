DROP TRIGGER IF EXISTS anime_url_slug_trigger ON "anime";
DROP FUNCTION IF EXISTS anime_assign_url_slug();
DROP INDEX IF EXISTS "IDX_anime_url_slug";
ALTER TABLE "anime" DROP COLUMN IF EXISTS "url_slug";
-- anime_slug_base is also used by work's trigger, which is dropped first on
-- the way down; drop it last.
DROP FUNCTION IF EXISTS anime_slug_base(text);
