-- TypeORM 1787616000000-AddSeasonNumberToAnime with the trigger function as
-- 1787702400000-SeasonNumberDeleteFallsBack left it.
--
-- thetvdb_link belongs to scraper-api, not this service, and may not exist
-- yet (a fresh database, or migrations run in another order). The trigger is
-- only attached when it does; scraper-api's own migrations are where the table
-- comes from. The seed from existing links is a one-off and not repeated.
ALTER TABLE "anime" ADD COLUMN IF NOT EXISTS "season_number" integer;

CREATE OR REPLACE FUNCTION anime_sync_season_number() RETURNS trigger AS $$
DECLARE
    remaining integer;
BEGIN
    IF TG_OP = 'DELETE' THEN
        SELECT l.season_number INTO remaining
        FROM "thetvdb_link" l
        WHERE l.anime_id = OLD.anime_id AND l.id <> OLD.id
        ORDER BY l.updated_at DESC NULLS LAST, l.created_at DESC NULLS LAST
        LIMIT 1;

        UPDATE "anime" SET season_number = remaining
        WHERE id = OLD.anime_id::uuid
          AND season_number IS DISTINCT FROM remaining;
        RETURN OLD;
    END IF;

    UPDATE "anime" SET season_number = NEW.season_number
    WHERE id = NEW.anime_id::uuid
      AND season_number IS DISTINCT FROM NEW.season_number;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

DO $$
BEGIN
    IF to_regclass('thetvdb_link') IS NOT NULL AND NOT EXISTS (
        SELECT 1 FROM pg_trigger WHERE tgname = 'thetvdb_link_season_number_trigger'
    ) THEN
        CREATE TRIGGER thetvdb_link_season_number_trigger
        AFTER INSERT OR UPDATE OR DELETE ON "thetvdb_link"
        FOR EACH ROW EXECUTE FUNCTION anime_sync_season_number();
    END IF;
END $$;
