-- TypeORM 1633760000890-myanimelistlinkdb, with 1682994836326's defaults.
CREATE TABLE IF NOT EXISTS "myanimelist_link" (
    "id" SERIAL NOT NULL,
    "name" character varying NOT NULL,
    "link" character varying NOT NULL,
    "type" character varying NOT NULL DEFAULT 'anime',
    "created_at" TIMESTAMP NOT NULL DEFAULT now(),
    "updated_at" TIMESTAMP NOT NULL DEFAULT now(),
    CONSTRAINT "PK_myanimelist_link_id" PRIMARY KEY ("id")
);
