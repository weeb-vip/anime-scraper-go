-- TypeORM 1787184000000-GeneralizeMyanimelistLinkRecordId, without the
-- one-off duplicate collapse and backfill (production has run them; a new
-- database has nothing to collapse).
ALTER TABLE "myanimelist_link" ADD COLUMN IF NOT EXISTS "record_id" character varying(36);
CREATE UNIQUE INDEX IF NOT EXISTS "IDX_myanimelist_link_link" ON "myanimelist_link" ("link");
CREATE INDEX IF NOT EXISTS "IDX_myanimelist_link_type_record" ON "myanimelist_link" ("type", "record_id");
