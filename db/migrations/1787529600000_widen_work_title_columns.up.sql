-- TypeORM 1787529600000-WidenWorkTitleColumns: varchar(255) -> text, only
-- where a column is still varchar.
DO $$
DECLARE
    col text;
BEGIN
    FOREACH col IN ARRAY ARRAY['title_en', 'title_jp', 'title_romaji'] LOOP
        IF EXISTS (
            SELECT 1 FROM information_schema.columns
            WHERE table_schema = current_schema() AND table_name = 'work'
              AND column_name = col AND data_type <> 'text'
        ) THEN
            EXECUTE format('ALTER TABLE "work" ALTER COLUMN %I TYPE text', col);
        END IF;
    END LOOP;
END $$;
