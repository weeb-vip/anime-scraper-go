-- TypeORM 1787011200000-AddUrlSlugToAnime. See that migration for why a slug
-- is assigned once on insert and never recomputed.
ALTER TABLE "anime" ADD COLUMN IF NOT EXISTS "url_slug" character varying(255);
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_anime_url_slug" ON "anime" ("url_slug");

CREATE OR REPLACE FUNCTION anime_slug_base(title text) RETURNS text AS $$
    SELECT btrim(lower(regexp_replace(coalesce(title, ''), '[^a-zA-Z0-9]+', '-', 'g')), '-')
$$ LANGUAGE sql IMMUTABLE;

CREATE OR REPLACE FUNCTION anime_assign_url_slug() RETURNS trigger AS $$
DECLARE
    base text;
    candidate text;
    yr text;
    ty text;
BEGIN
    IF NEW.url_slug IS NOT NULL AND NEW.url_slug <> '' THEN
        RETURN NEW;
    END IF;

    base := anime_slug_base(coalesce(nullif(NEW.title_en, ''), NEW.title_jp));

    IF base IS NULL OR base = '' THEN
        NEW.url_slug := 'anime-' || left(replace(NEW.id::text, '-', ''), 12);
        RETURN NEW;
    END IF;

    IF length(base) > 80 THEN
        base := btrim(regexp_replace(left(base, 80), '-[^-]*$', ''), '-');
        IF base = '' THEN
            base := left(anime_slug_base(coalesce(nullif(NEW.title_en, ''), NEW.title_jp)), 80);
        END IF;
    END IF;

    candidate := base;
    IF NOT EXISTS (SELECT 1 FROM anime WHERE url_slug = candidate AND id <> NEW.id) THEN
        NEW.url_slug := candidate;
        RETURN NEW;
    END IF;

    yr := to_char(NEW.start_date, 'YYYY');
    IF yr IS NOT NULL THEN
        candidate := base || '-' || yr;
        IF NOT EXISTS (SELECT 1 FROM anime WHERE url_slug = candidate AND id <> NEW.id) THEN
            NEW.url_slug := candidate;
            RETURN NEW;
        END IF;
    END IF;

    ty := anime_slug_base(NEW.type);
    IF yr IS NOT NULL AND ty <> '' THEN
        candidate := base || '-' || yr || '-' || ty;
        IF NOT EXISTS (SELECT 1 FROM anime WHERE url_slug = candidate AND id <> NEW.id) THEN
            NEW.url_slug := candidate;
            RETURN NEW;
        END IF;
    END IF;

    IF ty <> '' THEN
        candidate := base || '-' || ty;
        IF NOT EXISTS (SELECT 1 FROM anime WHERE url_slug = candidate AND id <> NEW.id) THEN
            NEW.url_slug := candidate;
            RETURN NEW;
        END IF;
    END IF;

    NEW.url_slug := base || '-' || left(replace(NEW.id::text, '-', ''), 8);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_trigger WHERE tgname = 'anime_url_slug_trigger' AND tgrelid = '"anime"'::regclass
    ) THEN
        CREATE TRIGGER anime_url_slug_trigger
        BEFORE INSERT OR UPDATE ON "anime"
        FOR EACH ROW EXECUTE FUNCTION anime_assign_url_slug();
    END IF;
END $$;
