-- TypeORM 1787788800000-CharacterIdentityAndTitleLinks, without the one-off
-- seeding of anime_character_anime_link from the legacy rows.
ALTER TABLE "anime_character" ADD COLUMN IF NOT EXISTS "mal_character_id" integer;
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_anime_character_mal_character_id" ON "anime_character" ("mal_character_id");
DO $$
BEGIN
    IF EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema() AND table_name = 'anime_character'
          AND column_name = 'anime_id' AND is_nullable = 'NO'
    ) THEN
        ALTER TABLE "anime_character" ALTER COLUMN "anime_id" DROP NOT NULL;
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS "anime_character_anime_link" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "anime_id" character varying NOT NULL,
    "character_id" character varying NOT NULL,
    "character_name" character varying NOT NULL,
    "role" character varying NOT NULL,
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    CONSTRAINT "PK_anime_character_anime_link_id" PRIMARY KEY ("id")
);
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_anime_character_anime_link_anime_character" ON "anime_character_anime_link" ("anime_id", "character_id");
CREATE INDEX IF NOT EXISTS "IDX_anime_character_anime_link_character" ON "anime_character_anime_link" ("character_id");

CREATE TABLE IF NOT EXISTS "work_character_link" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "work_id" character varying NOT NULL,
    "character_id" character varying NOT NULL,
    "character_name" character varying NOT NULL,
    "role" character varying NOT NULL,
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    CONSTRAINT "PK_work_character_link_id" PRIMARY KEY ("id")
);
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_work_character_link_work_character" ON "work_character_link" ("work_id", "character_id");
CREATE INDEX IF NOT EXISTS "IDX_work_character_link_character" ON "work_character_link" ("character_id");
