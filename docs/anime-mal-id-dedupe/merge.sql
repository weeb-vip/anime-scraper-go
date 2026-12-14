-- anime dedupe: merge the 18 duplicate anime pairs that share a mal_id, and
-- take the wrong mal_id off one row (17419), so that anime-scraper-go's
-- migration 1797177600004 can add the UNIQUE index on anime(mal_id).
--
-- Run in production in December 2026 (committed; 0 duplicate mal_id groups
-- left). Kept as the record and as the procedure for any duplicates found
-- later: write a new merge_pair list (pairs.md shows how pairs were judged),
-- since the preconditions below refuse a plan that no longer matches the
-- data -- re-running this file as it is stops at "plan is stale".
--
-- Run (one transaction, stops at the first error):
--   psql -U postgres -d anime -X -v ON_ERROR_STOP=1 -f merge.sql
--
-- Before the run: pause the scraper CronJobs (anime-scraper,
-- anime-scraper-yearly, anime-scraper-anilist-sync) and make sure no MAL
-- scrape is running from the admin panel; a scrape between the checks and
-- the commit could write to a loser. Downstream steps (RDS "weeb", Algolia,
-- thetvdb) are in pairs.md: the RDS episode cleanup must be done BEFORE this
-- commits, or anime-sync's delete of the loser fails on the episodes FK and
-- is swallowed.
--
-- For every pair the keeper is the older row (it has the AniList/MAL
-- external_ids, provenance and the original MAL link). Each child row of the
-- loser is moved to the keeper; where the keeper already has the same key
-- (season, character link, provenance field, source tag), the loser's row is
-- dropped instead. media_tag is re-derived for the keeper (retag_media).
-- Keeper columns that are NULL take the loser's value; nothing non-NULL on
-- the keeper is overwritten (the next scrape/sync refreshes by precedence).

\set ON_ERROR_STOP on
BEGIN;

CREATE TEMP TABLE merge_pair (
    mal_id integer PRIMARY KEY,
    keeper uuid NOT NULL UNIQUE,
    loser  uuid NOT NULL UNIQUE
) ON COMMIT DROP;

INSERT INTO merge_pair (mal_id, keeper, loser) VALUES
    ( 2515, '383e5127-74f8-4150-8384-aa3a9122ace0', '7c02c4c6-5efe-4696-80b4-2d4d13ae797e'),
    ( 2961, 'cae27d71-e93b-4ce9-b62d-7d0ce437c95d', 'a44cc9e7-d0da-498f-b76b-b4c9020a295f'),
    (50405, 'ab6bbee9-9af1-4a34-8a58-ea28ca93726a', 'f753e666-9105-48f5-b00b-47d476089123'),
    (60525, '79eca087-00d7-4a53-b43c-42e1d38411b8', 'aeb3e044-c5d6-4d1a-a8ce-f7b4b1f389fe'),
    (60555, 'cc6bb35c-b7c9-4baf-8b93-10e9ff0e690c', 'f0685654-50d8-4385-97ac-7f492971c925'),
    (61324, '45545121-e2e0-4435-8425-501bac918aba', '9abdd3f2-598e-4768-ae22-acc0be9d299f'),
    (61461, '0ca093f3-4f1f-44f3-8357-c42059a6470d', '4746b134-7dc9-4459-afb7-07818174672f'),
    (63381, 'b34a3abb-cc6c-4f11-bb0d-6df233d89166', 'b6749c87-30b8-47f6-94b4-efbb20aa3036'),
    (63912, '0c060f74-2666-40c6-b171-5ee7d159a33e', '010ec299-3d65-48b5-9c79-e7989f3e4b5d'),
    (63960, 'af2758cd-e483-42ca-b6c8-318f312ebaa9', '0dd8a580-571b-45a9-a51d-a69b16d914a9'),
    (64266, '498494a0-ed6f-4db0-965b-7a94b698222b', '31d47784-2b4f-4eef-a4aa-badd61250f5d'),
    (64317, '384cdca2-0564-43ac-a941-142f4fc7c6d2', 'e6617c9f-42a0-446a-b669-654f150cc21d'),
    (64441, '89445c1b-c6cd-4b78-9644-f5ec869c8646', 'b4b13913-56b8-478d-aee3-b77d39a9f916'),
    (64463, 'fc36722a-da1a-44cd-8748-43e737fb1db7', '821e2617-222d-42ce-a51a-aebd82772a79'),
    (64541, '14aad46c-be70-4f68-b2af-6027e8fa7866', 'e7d7f3ad-a38f-44b9-a84c-d0076d1b63f0'),
    (64694, '87792fa8-b1ee-40c3-abd1-6ea35f8ef39b', '0b1ece6c-e14b-4e82-b69d-7e8efd06db20'),
    (64823, 'b3437dd4-b947-4582-ae46-8ec3dfe6f8ec', 'af67aea3-f205-483c-92f1-4143d6e0a0a8'),
    (65182, '4dbfe726-b6ab-4769-b6b4-96ccfe5952c9', '1d22d389-9916-4e45-94ea-7e2482513afe');

-- 17419 is not a duplicate: 9c07f1b8 is "Dog Days' Specials" (2012, 13 eps,
-- holds the MAL link 17419), e753ff3b is "Dog Days'' Specials" (2015, 12 eps,
-- no MAL link, no external ids). The 2015 row's mal_id is wrong; it is
-- cleared, not merged. (MAL 17419 now answers 404; see pairs.md.)
CREATE TEMP TABLE clear_mal_id (id uuid PRIMARY KEY, mal_id integer NOT NULL) ON COMMIT DROP;
INSERT INTO clear_mal_id VALUES ('e753ff3b-817c-43d6-9cab-59708f8f2459', 17419);

CREATE TEMP TABLE merge_log (
    tbl text, action text, mal_id integer, n bigint
) ON COMMIT DROP;

-- 0. Preconditions: every row exists with the mal_id the plan was made for,
--    keeper and loser differ, and these are all the duplicates there are.
DO $$
DECLARE bad text;
BEGIN
    SELECT string_agg(p.mal_id::text, ', ') INTO bad
    FROM merge_pair p
    WHERE p.keeper = p.loser
       OR NOT EXISTS (SELECT 1 FROM anime a WHERE a.id = p.keeper AND a.mal_id = p.mal_id)
       OR NOT EXISTS (SELECT 1 FROM anime a WHERE a.id = p.loser  AND a.mal_id = p.mal_id);
    IF bad IS NOT NULL THEN
        RAISE EXCEPTION 'merge plan is stale for mal_id %: rows changed since it was written', bad;
    END IF;
    SELECT string_agg(c.mal_id::text, ', ') INTO bad
    FROM clear_mal_id c WHERE NOT EXISTS (SELECT 1 FROM anime a WHERE a.id = c.id AND a.mal_id = c.mal_id);
    IF bad IS NOT NULL THEN
        RAISE EXCEPTION 'clear_mal_id plan is stale for mal_id %', bad;
    END IF;
    SELECT string_agg(d.mal_id || ' (' || d.n || ' rows)', ', ') INTO bad
    FROM (SELECT mal_id, count(*) n FROM anime WHERE mal_id IS NOT NULL GROUP BY 1 HAVING count(*) > 1) d
    WHERE d.n <> 2
       OR (d.mal_id NOT IN (SELECT mal_id FROM merge_pair) AND d.mal_id NOT IN (SELECT mal_id FROM clear_mal_id));
    IF bad IS NOT NULL THEN
        RAISE EXCEPTION 'duplicates not covered by this plan: %', bad;
    END IF;
END $$;

-- Before counts, for the report.
CREATE TEMP TABLE before_counts ON COMMIT DROP AS
SELECT 'anime'::text AS tbl, count(*) AS n FROM anime
UNION ALL SELECT 'anime mal_id dup groups', count(*) FROM (SELECT mal_id FROM anime WHERE mal_id IS NOT NULL GROUP BY 1 HAVING count(*) > 1) d
UNION ALL SELECT 'anime_seasons', count(*) FROM anime_seasons
UNION ALL SELECT 'anime_episodes', count(*) FROM anime_episodes
UNION ALL SELECT 'anime_character', count(*) FROM anime_character
UNION ALL SELECT 'anime_character_anime_link', count(*) FROM anime_character_anime_link
UNION ALL SELECT 'external_id', count(*) FROM external_id
UNION ALL SELECT 'field_provenance', count(*) FROM field_provenance
UNION ALL SELECT 'media_source_tag', count(*) FROM media_source_tag
UNION ALL SELECT 'media_tag', count(*) FROM media_tag
UNION ALL SELECT 'myanimelist_link', count(*) FROM myanimelist_link
UNION ALL SELECT 'thetvdb_link', count(*) FROM thetvdb_link
UNION ALL SELECT 'unmapped_tag', count(*) FROM unmapped_tag;

-- 1. Keeper columns that are NULL take the loser's value.
WITH m AS (
    UPDATE anime k SET
        title_romaji   = COALESCE(k.title_romaji, l.title_romaji),
        title_kanji    = COALESCE(k.title_kanji, l.title_kanji),
        image_url      = COALESCE(k.image_url, l.image_url),
        synopsis       = COALESCE(k.synopsis, l.synopsis),
        episodes       = COALESCE(k.episodes, l.episodes),
        duration       = COALESCE(k.duration, l.duration),
        broadcast      = COALESCE(k.broadcast, l.broadcast),
        source         = COALESCE(k.source, l.source),
        rating         = COALESCE(k.rating, l.rating),
        start_date     = COALESCE(k.start_date, l.start_date),
        end_date       = COALESCE(k.end_date, l.end_date),
        anidbid        = COALESCE(k.anidbid, l.anidbid),
        thetvdbid      = COALESCE(k.thetvdbid, l.thetvdbid),
        source_work_id = COALESCE(k.source_work_id, l.source_work_id)
    FROM merge_pair p JOIN anime l ON l.id = p.loser
    WHERE k.id = p.keeper
      AND (k.title_romaji, k.title_kanji, k.image_url, k.synopsis, k.episodes, k.duration, k.broadcast,
           k.source, k.rating, k.start_date, k.end_date, k.anidbid, k.thetvdbid, k.source_work_id)
          IS DISTINCT FROM
          (COALESCE(k.title_romaji, l.title_romaji), COALESCE(k.title_kanji, l.title_kanji),
           COALESCE(k.image_url, l.image_url), COALESCE(k.synopsis, l.synopsis), COALESCE(k.episodes, l.episodes),
           COALESCE(k.duration, l.duration), COALESCE(k.broadcast, l.broadcast), COALESCE(k.source, l.source),
           COALESCE(k.rating, l.rating), COALESCE(k.start_date, l.start_date), COALESCE(k.end_date, l.end_date),
           COALESCE(k.anidbid, l.anidbid), COALESCE(k.thetvdbid, l.thetvdbid), COALESCE(k.source_work_id, l.source_work_id))
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime (keeper NULL columns filled)', 'filled', mal_id, count(*) FROM m GROUP BY mal_id;

-- 2. anime_seasons: UNIQUE (anime_id, season).
WITH d AS (
    DELETE FROM anime_seasons s USING merge_pair p
    WHERE s.anime_id = p.loser
      AND EXISTS (SELECT 1 FROM anime_seasons k WHERE k.anime_id = p.keeper AND k.season = s.season)
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_seasons', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
WITH m AS (
    UPDATE anime_seasons s SET anime_id = p.keeper, updated_at = now()
    FROM merge_pair p WHERE s.anime_id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_seasons', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 3. anime_episodes: no unique key; an episode number the keeper has wins.
WITH d AS (
    DELETE FROM anime_episodes e USING merge_pair p
    WHERE e.anime_id = p.loser::text
      AND EXISTS (SELECT 1 FROM anime_episodes k WHERE k.anime_id = p.keeper::text AND k.episode = e.episode)
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_episodes', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
WITH m AS (
    UPDATE anime_episodes e SET anime_id = p.keeper::text
    FROM merge_pair p WHERE e.anime_id = p.loser::text
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_episodes', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 4. anime_character (legacy per-anime rows; id is referenced by the link
--    tables, so rows are moved, never dropped).
WITH m AS (
    UPDATE anime_character c SET anime_id = p.keeper::text
    FROM merge_pair p WHERE c.anime_id = p.loser::text
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_character', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 5. anime_character_anime_link: UNIQUE (anime_id, character_id).
WITH d AS (
    DELETE FROM anime_character_anime_link c USING merge_pair p
    WHERE c.anime_id = p.loser::text
      AND EXISTS (SELECT 1 FROM anime_character_anime_link k WHERE k.anime_id = p.keeper::text AND k.character_id = c.character_id)
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_character_anime_link', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
WITH m AS (
    UPDATE anime_character_anime_link c SET anime_id = p.keeper::text
    FROM merge_pair p WHERE c.anime_id = p.loser::text
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime_character_anime_link', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 6. external_id: keyed on the source id, so a move cannot collide.
WITH m AS (
    UPDATE external_id e SET media_id = p.keeper
    FROM merge_pair p WHERE e.media_kind = 'anime' AND e.media_id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'external_id', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 7. field_provenance: PK (media_kind, media_id, field); the keeper's wins.
WITH d AS (
    DELETE FROM field_provenance f USING merge_pair p
    WHERE f.media_kind = 'anime' AND f.media_id = p.loser
      AND EXISTS (SELECT 1 FROM field_provenance k WHERE k.media_kind = 'anime' AND k.media_id = p.keeper AND k.field = f.field)
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'field_provenance', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
WITH m AS (
    UPDATE field_provenance f SET media_id = p.keeper
    FROM merge_pair p WHERE f.media_kind = 'anime' AND f.media_id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'field_provenance', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 8. media_source_tag: PK (media_kind, media_id, source, source_key).
WITH d AS (
    DELETE FROM media_source_tag s USING merge_pair p
    WHERE s.media_kind = 'anime' AND s.media_id = p.loser
      AND EXISTS (SELECT 1 FROM media_source_tag k WHERE k.media_kind = 'anime' AND k.media_id = p.keeper
                  AND k.source = s.source AND k.source_key = s.source_key)
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'media_source_tag', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
WITH m AS (
    UPDATE media_source_tag s SET media_id = p.keeper
    FROM merge_pair p WHERE s.media_kind = 'anime' AND s.media_id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'media_source_tag', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 9. media_tag is derived from media_source_tag: the loser's are dropped
--    and the keeper's re-derived from the merged source tags.
WITH d AS (
    DELETE FROM media_tag t USING merge_pair p
    WHERE t.media_kind = 'anime' AND t.media_id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'media_tag (loser rows; keeper re-derived)', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
SELECT count(*) AS keepers_retagged FROM (SELECT retag_media('anime', keeper) FROM merge_pair) r;

-- 10. myanimelist_link: both id columns (record_id is the generalized one,
--     anime_id the legacy one). Not captured by Debezium.
WITH m AS (
    UPDATE myanimelist_link l SET
        anime_id  = CASE WHEN l.anime_id  = p.loser::text THEN p.keeper::text ELSE l.anime_id END,
        record_id = CASE WHEN l.record_id = p.loser::text THEN p.keeper::text ELSE l.record_id END,
        updated_at = now()
    FROM merge_pair p
    WHERE l.anime_id = p.loser::text OR l.record_id = p.loser::text
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'myanimelist_link', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 11. thetvdb_link (scraper-api's; no unique key). A link the keeper
--     already has (same series and season) is dropped. Its trigger keeps
--     anime.season_number in step.
WITH d AS (
    DELETE FROM thetvdb_link t USING merge_pair p
    WHERE t.anime_id = p.loser::text
      AND EXISTS (SELECT 1 FROM thetvdb_link k WHERE k.anime_id = p.keeper::text
                  AND k.thetvdb_id = t.thetvdb_id AND k.season_number = t.season_number)
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'thetvdb_link', 'dropped', mal_id, count(*) FROM d GROUP BY mal_id;
WITH m AS (
    UPDATE thetvdb_link t SET anime_id = p.keeper::text, updated_at = now()
    FROM merge_pair p WHERE t.anime_id = p.loser::text
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'thetvdb_link', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 12. unmapped_tag.example_media_id (just an example title for the queue).
WITH m AS (
    UPDATE unmapped_tag u SET example_media_id = p.keeper
    FROM merge_pair p WHERE u.example_media_id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'unmapped_tag', 'moved', mal_id, count(*) FROM m GROUP BY mal_id;

-- 13. The losers go (anime_seasons would cascade; nothing is left to).
WITH d AS (
    DELETE FROM anime a USING merge_pair p WHERE a.id = p.loser
    RETURNING p.mal_id
) INSERT INTO merge_log SELECT 'anime', 'deleted', mal_id, count(*) FROM d GROUP BY mal_id;

-- 14. 17419: the wrong mal_id is cleared.
WITH m AS (
    UPDATE anime a SET mal_id = NULL, updated_at = now()
    FROM clear_mal_id c WHERE a.id = c.id
    RETURNING c.mal_id
) INSERT INTO merge_log SELECT 'anime (wrong mal_id cleared)', 'cleared', mal_id, count(*) FROM m GROUP BY mal_id;

-- 15. Verify: no duplicate mal_id left, nothing names a loser, every keeper
--     still holds its mal_id, and exactly the losers were deleted.
DO $$
DECLARE n bigint;
BEGIN
    SELECT count(*) INTO n FROM (SELECT mal_id FROM anime WHERE mal_id IS NOT NULL GROUP BY 1 HAVING count(*) > 1) d;
    IF n <> 0 THEN RAISE EXCEPTION 'verify: % mal_id groups still duplicated', n; END IF;

    SELECT count(*) INTO n FROM merge_pair p WHERE NOT EXISTS (SELECT 1 FROM anime a WHERE a.id = p.keeper AND a.mal_id = p.mal_id);
    IF n <> 0 THEN RAISE EXCEPTION 'verify: % keepers lost their row or mal_id', n; END IF;

    SELECT count(*) INTO n FROM anime a JOIN merge_pair p ON a.id = p.loser;
    IF n <> 0 THEN RAISE EXCEPTION 'verify: % losers still exist', n; END IF;

    SELECT
          (SELECT count(*) FROM anime_seasons x JOIN merge_pair p ON x.anime_id = p.loser)
        + (SELECT count(*) FROM anime_episodes x JOIN merge_pair p ON x.anime_id = p.loser::text)
        + (SELECT count(*) FROM anime_character x JOIN merge_pair p ON x.anime_id = p.loser::text)
        + (SELECT count(*) FROM anime_character_anime_link x JOIN merge_pair p ON x.anime_id = p.loser::text)
        + (SELECT count(*) FROM external_id x JOIN merge_pair p ON x.media_id = p.loser)
        + (SELECT count(*) FROM field_provenance x JOIN merge_pair p ON x.media_id = p.loser)
        + (SELECT count(*) FROM media_source_tag x JOIN merge_pair p ON x.media_id = p.loser)
        + (SELECT count(*) FROM media_tag x JOIN merge_pair p ON x.media_id = p.loser)
        + (SELECT count(*) FROM myanimelist_link x JOIN merge_pair p ON x.anime_id = p.loser::text OR x.record_id = p.loser::text)
        + (SELECT count(*) FROM thetvdb_link x JOIN merge_pair p ON x.anime_id = p.loser::text)
        + (SELECT count(*) FROM unmapped_tag x JOIN merge_pair p ON x.example_media_id = p.loser)
      INTO n;
    IF n <> 0 THEN RAISE EXCEPTION 'verify: % rows still name a loser', n; END IF;

    SELECT count(*) INTO n FROM anime a JOIN clear_mal_id c ON a.id = c.id WHERE a.mal_id IS NOT NULL;
    IF n <> 0 THEN RAISE EXCEPTION 'verify: wrong mal_id not cleared'; END IF;
END $$;

-- Report.
SELECT tbl, action, sum(n) AS rows FROM merge_log GROUP BY tbl, action ORDER BY tbl, action;
SELECT b.tbl, b.n AS before,
       CASE b.tbl
         WHEN 'anime' THEN (SELECT count(*) FROM anime)
         WHEN 'anime mal_id dup groups' THEN (SELECT count(*) FROM (SELECT mal_id FROM anime WHERE mal_id IS NOT NULL GROUP BY 1 HAVING count(*) > 1) d)
         WHEN 'anime_seasons' THEN (SELECT count(*) FROM anime_seasons)
         WHEN 'anime_episodes' THEN (SELECT count(*) FROM anime_episodes)
         WHEN 'anime_character' THEN (SELECT count(*) FROM anime_character)
         WHEN 'anime_character_anime_link' THEN (SELECT count(*) FROM anime_character_anime_link)
         WHEN 'external_id' THEN (SELECT count(*) FROM external_id)
         WHEN 'field_provenance' THEN (SELECT count(*) FROM field_provenance)
         WHEN 'media_source_tag' THEN (SELECT count(*) FROM media_source_tag)
         WHEN 'media_tag' THEN (SELECT count(*) FROM media_tag)
         WHEN 'myanimelist_link' THEN (SELECT count(*) FROM myanimelist_link)
         WHEN 'thetvdb_link' THEN (SELECT count(*) FROM thetvdb_link)
         WHEN 'unmapped_tag' THEN (SELECT count(*) FROM unmapped_tag)
       END AS after
FROM before_counts b ORDER BY b.tbl;
-- Per pair, for pairs.md.
SELECT mal_id, string_agg(tbl || ' ' || action || ' ' || n, '; ' ORDER BY tbl, action) AS moves
FROM merge_log GROUP BY mal_id ORDER BY mal_id;

COMMIT;
