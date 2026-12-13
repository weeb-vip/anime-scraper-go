-- TypeORM 1787356800000-AddUrlSlugToWork. The trigger function is the
-- version 1787443200000-AddTitleRomajiToWork replaced it with, so it is
-- created after title_romaji exists (next migration); the trigger itself is
-- created there too.
ALTER TABLE "work" ADD COLUMN IF NOT EXISTS "url_slug" character varying(255);
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_work_url_slug" ON "work" ("url_slug");
