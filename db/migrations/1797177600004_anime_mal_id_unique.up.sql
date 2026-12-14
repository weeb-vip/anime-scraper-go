-- anime.mal_id becomes unique, as work.mal_id is ("IDX_work_mal_id"): one
-- row per MAL id, so no scrape or sync can make a second. NULLs stay
-- allowed (rows with no MAL id). It replaces the plain "IDX_anime_mal_id".
--
-- Existing duplicates must be merged first, by the procedure in
-- docs/anime-mal-id-dedupe/ (merge.sql, pairs.md); not by the deduplicate
-- command, which matches by title. With any left this migration fails,
-- naming them, rather than skipping the index: golang-migrate then records
-- the version as dirty and nothing is changed (the file is one transaction).
DO $$
DECLARE
    dups text;
BEGIN
    IF to_regclass('public."IDX_anime_mal_id_unique"') IS NOT NULL THEN
        RETURN;
    END IF;
    SELECT string_agg(mal_id || ' (' || n || ' rows)', ', ' ORDER BY mal_id)
      INTO dups
      FROM (SELECT mal_id, count(*) AS n FROM "anime"
             WHERE mal_id IS NOT NULL GROUP BY mal_id HAVING count(*) > 1) d;
    IF dups IS NOT NULL THEN
        RAISE EXCEPTION 'anime.mal_id has duplicates; merge them before adding "IDX_anime_mal_id_unique": %', dups
            USING HINT = 'Merge them by the procedure in docs/anime-mal-id-dedupe/ (merge.sql, pairs.md), then set anime_scraper_go_migrations back to 1797177600003, dirty = false, and migrate up again.';
    END IF;
END
$$;

CREATE UNIQUE INDEX IF NOT EXISTS "IDX_anime_mal_id_unique" ON "anime" ("mal_id");
DROP INDEX IF EXISTS "IDX_anime_mal_id";
