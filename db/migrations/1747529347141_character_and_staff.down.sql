ALTER TABLE "anime_character" DROP COLUMN IF EXISTS "updated_at";
ALTER TABLE "anime_character" DROP COLUMN IF EXISTS "created_at";
ALTER TABLE "anime_character" DROP COLUMN IF EXISTS "image";
DROP TABLE IF EXISTS "anime_staff";
DROP TABLE IF EXISTS "anime_character_staff_link";
