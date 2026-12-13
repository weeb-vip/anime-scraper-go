-- When a sync last tried this source id, whatever came of it (stored,
-- unchanged, or the fetch failed). Sources without a listing of their own
-- (MangaUpdates) sync the least recently tried ids first, so a series that
-- is unchanged or cannot be fetched still moves to the back of the queue.
ALTER TABLE "external_id" ADD COLUMN IF NOT EXISTS "checked_at" timestamptz;
CREATE INDEX IF NOT EXISTS "external_id_source_checked" ON "external_id" ("media_kind", "source", "checked_at" NULLS FIRST);
