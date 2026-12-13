-- TypeORM 1633776368750-animetable, already in the shape 1682994836326 and
-- 1683284252837 left it: the list columns are JSON in text, the dates are
-- timestamptz and type defaults to 'anime'.
CREATE TABLE IF NOT EXISTS "anime" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "title_en" character varying,
    "title_jp" character varying,
    "title_romaji" character varying,
    "title_kanji" character varying,
    "type" character varying NOT NULL DEFAULT 'anime',
    "image_url" character varying,
    "synopsis" character varying,
    "episodes" integer,
    "status" character varying,
    "duration" character varying,
    "broadcast" character varying,
    "source" character varying,
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    "title_synonyms" text,
    "start_date" TIMESTAMP WITH TIME ZONE,
    "end_date" TIMESTAMP WITH TIME ZONE,
    "genres" text,
    "licensors" text,
    "studios" text,
    CONSTRAINT "PK_anime_id" PRIMARY KEY ("id")
);
