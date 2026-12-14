-- anime.mal_id becomes unique, as work.mal_id is ("IDX_work_mal_id"): one
-- row per MAL id, so no scrape or sync can make a second. NULLs stay
-- allowed (rows with no MAL id). It replaces the plain "IDX_anime_mal_id".
--
-- Existing duplicates must be merged first (the anime dedupe
-- merge script). With any left this migration fails, naming them, rather than
-- skipping the index: golang-migrate then records the version as dirty and
-- nothing is changed (the file is one transaction).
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
            USING HINT = 'Run the anime dedupe merge first; then clear the dirty migration version and migrate up again.';
    END IF;
END
$$;

CREATE UNIQUE INDEX IF NOT EXISTS "IDX_anime_mal_id_unique" ON "anime" ("mal_id");
DROP INDEX IF EXISTS "IDX_anime_mal_id";
