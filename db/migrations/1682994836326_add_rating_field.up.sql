-- TypeORM 1682994836326-add_rating_field. The column type changes it and
-- 1683284252837-remove_arrays made are folded into the anime table above.
ALTER TABLE "anime" ADD COLUMN IF NOT EXISTS "rating" character varying;
