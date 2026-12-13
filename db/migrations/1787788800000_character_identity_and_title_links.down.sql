DROP TABLE IF EXISTS "work_character_link";
DROP TABLE IF EXISTS "anime_character_anime_link";
DELETE FROM "anime_character" WHERE "anime_id" IS NULL;
ALTER TABLE "anime_character" ALTER COLUMN "anime_id" SET NOT NULL;
DROP INDEX IF EXISTS "IDX_anime_character_mal_character_id";
ALTER TABLE "anime_character" DROP COLUMN IF EXISTS "mal_character_id";
