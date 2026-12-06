-- ByteFlyo Shop — migration 003: product categories (category-extensible catalogue)
--
-- v1 launches with phones only, but the site is NOT phones-only forever:
-- laptops, PC accessories and everything else will follow under the same
-- ByteFlyo Shop brand. So products are grouped by category, and every
-- product carries generic specs (JSONB) in addition to the phone columns.
--
-- Adding a future category is ONE row in `categories` + data import:
-- no schema change, no route change, no template rewrite.
--   * /phone/{slug} stays the canonical URL for phones (SEO continuity).
--   * every other category uses the generic /product/{slug} URL.
--   * the model page renders specs from `specs` when present, and falls
--     back to the phone columns (chipset/display/battery/camera) for
--     phones, so old rows render exactly as before.
--   * `phone_images` is renamed to `product_images`: images are per
--     product, not per phone.

CREATE TABLE IF NOT EXISTS categories (
  id SERIAL PRIMARY KEY,
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  plural_name TEXT NOT NULL DEFAULT '',
  sort_order INT NOT NULL DEFAULT 0,
  active BOOLEAN NOT NULL DEFAULT TRUE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- v1's only category. Future categories (laptops, accessories, ...) are
-- added here by INSERT — never by a migration.
INSERT INTO categories (name, slug, plural_name, sort_order)
VALUES ('Phones', 'phones', 'Mobile Phones', 10)
ON CONFLICT (slug) DO NOTHING;

ALTER TABLE models ADD COLUMN IF NOT EXISTS category_id INT REFERENCES categories(id);
ALTER TABLE models ADD COLUMN IF NOT EXISTS specs JSONB NOT NULL DEFAULT '{}';

-- Every existing row is a phone.
UPDATE models SET category_id = (SELECT id FROM categories WHERE slug = 'phones')
WHERE category_id IS NULL;

ALTER TABLE models ALTER COLUMN category_id SET NOT NULL;

CREATE INDEX IF NOT EXISTS idx_models_category ON models(category_id);

-- Images belong to products, not just phones.
ALTER TABLE IF EXISTS phone_images RENAME TO product_images;
