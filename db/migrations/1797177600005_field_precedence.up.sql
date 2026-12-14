-- Field precedence in the database: which sources may supply each merged
-- field, in order, per kind. The admin panel edits it (through scraper-api);
-- the merger reads it (catalog.PrecedenceCache) and falls back to the
-- compiled defaults in internal/catalog/precedence.go for any missing row.
--
-- field is the merge field's name (catalog.Field: title_native,
-- start_date...), the same for anime and work, not the column it lands in.
-- The image field has no row: the highest resolution wins, whatever the
-- source. A source not in the list never wins the field.
--
-- default_sources is precedence.go's list, so scraper-api can show it and
-- reset a field to it without a copy of its own. Seeded from precedence.go;
-- rows already present (edited by an admin) are left as they are.
-- catalog.TestMigrationSeedMatchesDefaults and the dbtest
-- TestFieldPrecedenceSeedAndOverride keep the seed and precedence.go in step:
-- changing a default in precedence.go needs a migration that updates
-- default_sources (and sources, where an admin has not changed them).
CREATE TABLE IF NOT EXISTS "field_precedence" (
    "media_kind" varchar(10)  NOT NULL,
    "field"      varchar(60)  NOT NULL,
    "sources"    text[]       NOT NULL,
    "default_sources" text[]  NOT NULL,
    "updated_at" timestamptz  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    -- "seed" for this migration, otherwise the admin who saved it.
    "updated_by" varchar(200) NOT NULL DEFAULT 'seed',
    PRIMARY KEY ("media_kind", "field"),
    CONSTRAINT "field_precedence_kind" CHECK ("media_kind" IN ('anime', 'work')),
    CONSTRAINT "field_precedence_sources" CHECK (cardinality("sources") > 0)
);

INSERT INTO "field_precedence" ("media_kind", "field", "sources", "default_sources")
SELECT d.kind, d.field, d.sources::text[], d.sources::text[] FROM (VALUES
    ('anime', 'title_romaji', '{anilist,myanimelist,kitsu}'),
    ('anime', 'title_en',     '{anilist,myanimelist,kitsu}'),
    ('anime', 'title_native', '{anilist,myanimelist,kitsu}'),
    ('anime', 'synopsis',     '{anilist,myanimelist,kitsu}'),
    ('anime', 'start_date',   '{anilist,myanimelist}'),
    ('anime', 'end_date',     '{anilist,myanimelist}'),
    ('anime', 'status',       '{anilist,myanimelist}'),
    ('anime', 'episodes',     '{myanimelist,anilist}'),
    ('anime', 'duration',     '{myanimelist,anilist}'),
    ('anime', 'source_work',  '{anilist,myanimelist}'),
    ('work',  'title_romaji', '{anilist,myanimelist,kitsu}'),
    ('work',  'title_en',     '{anilist,myanimelist,kitsu}'),
    ('work',  'title_native', '{anilist,myanimelist,kitsu}'),
    ('work',  'synopsis',     '{anilist,myanimelist,kitsu}'),
    ('work',  'start_date',   '{anilist,myanimelist}'),
    ('work',  'end_date',     '{anilist,myanimelist}'),
    ('work',  'status',       '{mangaupdates,myanimelist,anilist}'),
    ('work',  'chapters',     '{mangaupdates,myanimelist,anilist}'),
    ('work',  'volumes',      '{mangaupdates,myanimelist,anilist}')
) AS d (kind, field, sources)
ON CONFLICT ("media_kind", "field") DO NOTHING;

-- Who locked a field: an admin's email (scraper-api, as the admin panel's
-- proxy forwards it) or 'scraper' (a lock made by anime-scraper-go). Every
-- unlock clears it; NULL also for locks made before this column.
ALTER TABLE "field_provenance" ADD COLUMN IF NOT EXISTS "locked_by" varchar(200);
