-- TypeORM 1787270400000-AddWorkTableAndAnimeSourceWork. Created with the
-- column types later migrations settled on (score double precision from
-- 1787360400000, title_en/title_jp text from 1787529600000); those
-- migrations then have nothing to change.
CREATE TABLE IF NOT EXISTS "work" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "mal_id" integer,
    "type" character varying(32) NOT NULL DEFAULT 'MANGA',
    "title_en" text,
    "title_jp" text,
    "title_synonyms" text,
    "synopsis" text,
    "image_url" character varying(512),
    "status" character varying(64),
    "volumes" integer,
    "chapters" integer,
    "published_from" TIMESTAMP WITH TIME ZONE,
    "published_to" TIMESTAMP WITH TIME ZONE,
    "demographic" character varying(64),
    "serialization" character varying(255),
    "authors" text,
    "score" double precision,
    "ranking" integer,
    "members" integer,
    "favorites" integer,
    "created_at" TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP WITH TIME ZONE NOT NULL DEFAULT now(),
    CONSTRAINT "PK_work_id" PRIMARY KEY ("id")
);
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_work_mal_id" ON "work" ("mal_id");
CREATE INDEX IF NOT EXISTS "IDX_work_type" ON "work" ("type");

-- No foreign key: scrape order is not dependency order.
ALTER TABLE "anime" ADD COLUMN IF NOT EXISTS "source_work_id" uuid;
CREATE INDEX IF NOT EXISTS "IDX_anime_source_work_id" ON "anime" ("source_work_id");
