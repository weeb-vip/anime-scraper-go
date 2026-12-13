-- TypeORM 1787360400000-WorkScoreToDoublePrecision. Only alters a column
-- still numeric, so it is a no-op where it already ran.
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema() AND table_name = 'work'
          AND column_name = 'score' AND data_type <> 'double precision'
    ) THEN
        ALTER TABLE "work" ALTER COLUMN "score" TYPE double precision;
    END IF;
END $$;
