-- NOT NULL without a default, as TypeORM added them; fine on a new or
-- already-migrated table, and IF NOT EXISTS skips them on production.
ALTER TABLE "anime_character_staff_link" ADD COLUMN IF NOT EXISTS "character_name" character varying NOT NULL;
ALTER TABLE "anime_character_staff_link" ADD COLUMN IF NOT EXISTS "staff_given_name" character varying NOT NULL;
ALTER TABLE "anime_character_staff_link" ADD COLUMN IF NOT EXISTS "staff_family_name" character varying NOT NULL;
