-- TypeORM 1747529347141-character_and_staff, with 1747605496148 (names on the
-- link) and 1748199934660 (staff language).
CREATE TABLE IF NOT EXISTS "anime_character_staff_link" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "character_id" character varying NOT NULL,
    "staff_id" character varying NOT NULL,
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    CONSTRAINT "PK_7cb0007232fbec561bebe1e13dc" PRIMARY KEY ("id")
);

CREATE TABLE IF NOT EXISTS "anime_staff" (
    "id" uuid NOT NULL DEFAULT uuid_generate_v4(),
    "given_name" character varying NOT NULL,
    "family_name" character varying NOT NULL,
    "image" character varying,
    "birthday" character varying,
    "birth_place" character varying,
    "blood_type" character varying,
    "hobbies" character varying,
    "summary" character varying,
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    CONSTRAINT "PK_6ef4803d840d630832769ae3b69" PRIMARY KEY ("id")
);

ALTER TABLE "anime_character" ADD COLUMN IF NOT EXISTS "image" character varying;
ALTER TABLE "anime_character" ADD COLUMN IF NOT EXISTS "created_at" TIMESTAMP NOT NULL DEFAULT now();
ALTER TABLE "anime_character" ADD COLUMN IF NOT EXISTS "updated_at" TIMESTAMP NOT NULL DEFAULT now();
