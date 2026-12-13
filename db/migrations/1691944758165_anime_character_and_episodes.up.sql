-- TypeORM 1691944758165-anime_character_episode_table with 1691975975261
-- (title_jp), 1691976943232 (title -> title_en) and 1691977679901 (aired as
-- timestamptz) applied. The episode table has no timestamps
-- (1747489215223 dropped them).
CREATE TABLE IF NOT EXISTS "anime_character" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "anime_id" character varying NOT NULL,
    "name" character varying NOT NULL,
    "role" character varying NOT NULL,
    "birthday" character varying,
    "zodiac" character varying,
    "gender" character varying,
    "race" character varying,
    "height" character varying,
    "weight" character varying,
    "title" character varying,
    "martial_status" character varying,
    "summary" character varying,
    CONSTRAINT "PK_4ade0f9733454606085cb0b43a0" PRIMARY KEY ("id")
);

CREATE TABLE IF NOT EXISTS "anime_episodes" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "anime_id" character varying NOT NULL,
    "episode" integer NOT NULL,
    "title_en" character varying,
    "aired" TIMESTAMP WITH TIME ZONE,
    "synopsis" character varying,
    CONSTRAINT "PK_cfded8ca0fc506bba0ecfab421f" PRIMARY KEY ("id")
);

ALTER TABLE "anime_episodes" ADD COLUMN IF NOT EXISTS "title_jp" character varying;
