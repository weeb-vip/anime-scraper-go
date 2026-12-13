-- TypeORM 1787443200000-AddTitleRomajiToWork (text per 1787529600000), and
-- work's slug trigger from 1787356800000 in its final form.
ALTER TABLE "work" ADD COLUMN IF NOT EXISTS "title_romaji" text;

CREATE OR REPLACE FUNCTION work_assign_url_slug() RETURNS trigger AS $$
DECLARE
    base text;
    candidate text;
    yr text;
    ty text;
BEGIN
    IF NEW.url_slug IS NOT NULL AND NEW.url_slug <> '' THEN
        RETURN NEW;
    END IF;

    base := anime_slug_base(coalesce(nullif(NEW.title_en, ''), nullif(NEW.title_romaji, ''), NEW.title_jp));

    IF base IS NULL OR base = '' THEN
        NEW.url_slug := 'manga-' || left(replace(NEW.id::text, '-', ''), 12);
        RETURN NEW;
    END IF;

    IF length(base) > 80 THEN
        base := btrim(regexp_replace(left(base, 80), '-[^-]*$', ''), '-');
        IF base = '' THEN
            base := left(anime_slug_base(coalesce(nullif(NEW.title_en, ''), nullif(NEW.title_romaji, ''), NEW.title_jp)), 80);
        END IF;
    END IF;

    candidate := base;
    IF NOT EXISTS (SELECT 1 FROM "work" WHERE url_slug = candidate AND id <> NEW.id) THEN
        NEW.url_slug := candidate;
        RETURN NEW;
    END IF;

    yr := to_char(NEW.published_from, 'YYYY');
    IF yr IS NOT NULL THEN
        candidate := base || '-' || yr;
        IF NOT EXISTS (SELECT 1 FROM "work" WHERE url_slug = candidate AND id <> NEW.id) THEN
            NEW.url_slug := candidate;
            RETURN NEW;
        END IF;
    END IF;

    ty := anime_slug_base(NEW.type);
    IF yr IS NOT NULL AND ty <> '' THEN
        candidate := base || '-' || yr || '-' || ty;
        IF NOT EXISTS (SELECT 1 FROM "work" WHERE url_slug = candidate AND id <> NEW.id) THEN
            NEW.url_slug := candidate;
            RETURN NEW;
        END IF;
    END IF;

    IF ty <> '' THEN
        candidate := base || '-' || ty;
        IF NOT EXISTS (SELECT 1 FROM "work" WHERE url_slug = candidate AND id <> NEW.id) THEN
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
        SELECT 1 FROM pg_trigger WHERE tgname = 'work_url_slug_trigger' AND tgrelid = '"work"'::regclass
    ) THEN
        CREATE TRIGGER work_url_slug_trigger
        BEFORE INSERT OR UPDATE ON "work"
        FOR EACH ROW EXECUTE FUNCTION work_assign_url_slug();
    END IF;
END $$;
