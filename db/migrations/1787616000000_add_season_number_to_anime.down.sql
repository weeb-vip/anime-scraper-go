DO $$
BEGIN
    IF to_regclass('thetvdb_link') IS NOT NULL THEN
        DROP TRIGGER IF EXISTS thetvdb_link_season_number_trigger ON "thetvdb_link";
    END IF;
END $$;
DROP FUNCTION IF EXISTS anime_sync_season_number();
ALTER TABLE "anime" DROP COLUMN IF EXISTS "season_number";
