-- TypeORM 1756748899044-AddAnimeSeasonsTable. (1756741291469 added
-- anime.season and 1756749468921 moved it here and dropped it again.)
DO $$
BEGIN
    IF NOT EXISTS (
        SELECT 1 FROM pg_type t JOIN pg_namespace n ON n.oid = t.typnamespace
        WHERE t.typname = 'anime_seasons_status_enum' AND n.nspname = 'public'
    ) THEN
        CREATE TYPE "public"."anime_seasons_status_enum" AS ENUM('new', 'continuing', 'final', 'unknown');
    END IF;
END $$;

CREATE TABLE IF NOT EXISTS "anime_seasons" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "season" character varying NOT NULL,
    "status" "public"."anime_seasons_status_enum" NOT NULL DEFAULT 'unknown',
    "episode_count" integer,
    "notes" text,
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    "anime_id" uuid,
    CONSTRAINT "UQ_anime_season" UNIQUE ("anime_id", "season"),
    CONSTRAINT "PK_anime_seasons" PRIMARY KEY ("id"),
    CONSTRAINT "FK_anime_seasons_anime_id" FOREIGN KEY ("anime_id") REFERENCES "anime"("id") ON DELETE CASCADE ON UPDATE NO ACTION
);

CREATE INDEX IF NOT EXISTS "IDX_season" ON "anime_seasons" ("season");
CREATE INDEX IF NOT EXISTS "IDX_status" ON "anime_seasons" ("status");
