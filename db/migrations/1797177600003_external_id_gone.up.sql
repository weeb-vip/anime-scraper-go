-- A source answering that an id no longer exists is not believed at once:
-- gone_count counts its "gone" answers in a row (a successful fetch resets
-- it), and only a second one retires the row. A retired row is kept, not
-- deleted, so a crossref naming the same id (MangaDex's MangaUpdates link)
-- cannot link it again; retired rows are not synced and do not match.
ALTER TABLE "external_id" ADD COLUMN IF NOT EXISTS "gone_count" integer NOT NULL DEFAULT 0;
ALTER TABLE "external_id" ADD COLUMN IF NOT EXISTS "gone_at" timestamptz;
ALTER TABLE "external_id" ADD COLUMN IF NOT EXISTS "retired_at" timestamptz;
