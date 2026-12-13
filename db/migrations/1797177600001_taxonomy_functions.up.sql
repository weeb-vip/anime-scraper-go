-- media_tag derivation (design: "Multi-source catalog and tag normalisation").
-- These names and signatures are a contract: scraper-api calls them after an
-- admin maps or ignores a tag. Idempotent: CREATE OR REPLACE.
--
-- For one title, each media_source_tag row whose (source, source_key) has a
-- tag_alias pointing at a tag (not ignored) contributes to that tag:
--   sources    sorted distinct source names
--   score      LEAST(1, MAX(strength) + 0.1 * (distinct sources - 1)), where a
--              row's strength is rank / 100.0, or 1.0 when the source does not
--              rank its tags
--   is_spoiler bool_or over the rows
-- Unaliased and ignored source tags contribute nothing.

-- retag_media_rows replaces one title's media_tag rows with what its source
-- tags derive to: rows no longer derived are deleted, the rest upserted.
-- Internal: call retag_media.
CREATE OR REPLACE FUNCTION retag_media_rows(p_kind text, p_id uuid) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    WITH derived AS (
        SELECT a.tag_id,
               array_agg(DISTINCT s.source::text ORDER BY s.source::text) AS sources,
               LEAST(1.0,
                     MAX(CASE WHEN s.rank IS NULL THEN 1.0 ELSE s.rank / 100.0 END)
                     + 0.1 * (count(DISTINCT s.source) - 1))::real AS score,
               bool_or(s.is_spoiler) AS is_spoiler
        FROM media_source_tag s
        JOIN tag_alias a ON a.source = s.source AND a.source_key = s.source_key
        WHERE s.media_kind = p_kind AND s.media_id = p_id
          AND NOT a.ignored AND a.tag_id IS NOT NULL
        GROUP BY a.tag_id
    ), removed AS (
        DELETE FROM media_tag m
        WHERE m.media_kind = p_kind AND m.media_id = p_id
          AND NOT EXISTS (SELECT 1 FROM derived d WHERE d.tag_id = m.tag_id)
    )
    INSERT INTO media_tag (media_kind, media_id, tag_id, sources, score, is_spoiler, updated_at)
    SELECT p_kind, p_id, d.tag_id, d.sources, d.score, d.is_spoiler, now()
    FROM derived d
    ON CONFLICT (media_kind, media_id, tag_id) DO UPDATE SET
        sources    = EXCLUDED.sources,
        score      = EXCLUDED.score,
        is_spoiler = EXCLUDED.is_spoiler,
        updated_at = now()
    -- Unchanged rows keep their updated_at, so readers syncing on it only
    -- see real changes.
    WHERE (media_tag.sources, media_tag.score, media_tag.is_spoiler)
          IS DISTINCT FROM (EXCLUDED.sources, EXCLUDED.score, EXCLUDED.is_spoiler);
END
$$;

-- retag_media re-derives one title. It holds a per-title lock to the end of
-- the transaction: two writers of the same title (two sources scraped at
-- once) each derive after the other has committed, so neither misses the
-- other's rows. Call it in the transaction that changed the source tags.
CREATE OR REPLACE FUNCTION retag_media(p_kind text, p_id uuid) RETURNS void
LANGUAGE plpgsql AS $$
BEGIN
    PERFORM pg_advisory_xact_lock(hashtextextended('retag_media:' || p_kind || ':' || p_id::text, 0));
    PERFORM retag_media_rows(p_kind, p_id);
END
$$;

-- retag_source_key re-derives every title carrying source/key and returns how
-- many titles that was. It takes no per-title locks (a popular tag would
-- exhaust the lock table): a title written concurrently is re-derived again
-- by its writer's retag_media.
CREATE OR REPLACE FUNCTION retag_source_key(p_source text, p_key text) RETURNS integer
LANGUAGE plpgsql AS $$
DECLARE
    r record;
    n integer := 0;
BEGIN
    FOR r IN
        SELECT DISTINCT media_kind, media_id FROM media_source_tag
        WHERE source = p_source AND source_key = p_key
        ORDER BY media_kind, media_id
    LOOP
        PERFORM retag_media_rows(r.media_kind, r.media_id);
        n := n + 1;
    END LOOP;
    RETURN n;
END
$$;

-- retag_all re-derives every title with source tags or derived tags (a title
-- whose source tags are all gone loses its media_tag rows) and returns how
-- many titles that was. No per-title locks, as in retag_source_key.
CREATE OR REPLACE FUNCTION retag_all() RETURNS integer
LANGUAGE plpgsql AS $$
DECLARE
    r record;
    n integer := 0;
BEGIN
    FOR r IN
        SELECT media_kind, media_id FROM media_source_tag
        UNION
        SELECT media_kind, media_id FROM media_tag
        ORDER BY media_kind, media_id
    LOOP
        PERFORM retag_media_rows(r.media_kind, r.media_id);
        n := n + 1;
    END LOOP;
    RETURN n;
END
$$;
