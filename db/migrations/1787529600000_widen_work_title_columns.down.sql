UPDATE "work" SET "title_en" = left("title_en", 255) WHERE length("title_en") > 255;
UPDATE "work" SET "title_jp" = left("title_jp", 255) WHERE length("title_jp") > 255;
UPDATE "work" SET "title_romaji" = left("title_romaji", 255) WHERE length("title_romaji") > 255;
ALTER TABLE "work" ALTER COLUMN "title_en" TYPE character varying(255);
ALTER TABLE "work" ALTER COLUMN "title_jp" TYPE character varying(255);
ALTER TABLE "work" ALTER COLUMN "title_romaji" TYPE character varying(255);
