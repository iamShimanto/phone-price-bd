-- ByteFlyo Shop — migration 002: phone images.
-- One row per stored image variant (original / thumb / medium / large).
-- image_key is the storage key (R2 object key, or local path under
-- web/static/uploads/). Only ONE is_primary=true per model, enforced by
-- the partial unique index below.

CREATE TABLE IF NOT EXISTS phone_images (
  id SERIAL PRIMARY KEY,
  model_id INT NOT NULL REFERENCES models(id) ON DELETE CASCADE,
  image_key TEXT NOT NULL UNIQUE,
  sort_order INT NOT NULL DEFAULT 0,
  is_primary BOOLEAN NOT NULL DEFAULT FALSE,
  colour TEXT NOT NULL DEFAULT '',
  alt_text TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL DEFAULT '',
  width INT,
  height INT,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_phone_images_model_sort ON phone_images(model_id, sort_order);

-- At most one primary image per model. Clearing the old primary is done
-- in the application (Store.AddImage / Store.SetPrimary); this index is
-- the backstop so two primaries can never exist even on a race.
CREATE UNIQUE INDEX IF NOT EXISTS idx_phone_images_one_primary ON phone_images(model_id) WHERE is_primary;
