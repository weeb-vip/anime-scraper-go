-- TypeORM 1756741291469 + 1756749468921: anime.season existed briefly and was
-- moved into anime_seasons. Only does anything on a database caught between
-- the two.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema() AND table_name = 'anime' AND column_name = 'season'
    ) THEN
        INSERT INTO anime_seasons (anime_id, season, status, created_at, updated_at)
        SELECT id, season, 'unknown', NOW(), NOW()
        FROM anime
        WHERE season IS NOT NULL
        ON CONFLICT (anime_id, season) DO NOTHING;
        ALTER TABLE "anime" DROP COLUMN "season";
    END IF;
END $$;
