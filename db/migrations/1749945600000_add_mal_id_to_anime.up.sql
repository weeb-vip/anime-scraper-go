-- TypeORM 1749945600000-add_mal_id_to_anime, without its one-off backfill.
ALTER TABLE "anime" ADD COLUMN IF NOT EXISTS "mal_id" integer;
CREATE INDEX IF NOT EXISTS "IDX_anime_mal_id" ON "anime" ("mal_id");
