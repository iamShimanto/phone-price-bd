CREATE EXTENSION IF NOT EXISTS pg_trgm;

-- ByteFlyo Shop — PostgreSQL schema (001)
-- Append-only price history; nothing publishes in Draft; no invented prices (NULL = not verified).

CREATE TABLE IF NOT EXISTS brands (
  id SERIAL PRIMARY KEY,
  name TEXT NOT NULL UNIQUE,
  slug TEXT NOT NULL UNIQUE,
  active BOOLEAN NOT NULL DEFAULT TRUE,
  logo_url TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS models (
  id SERIAL PRIMARY KEY,
  brand_id INT NOT NULL REFERENCES brands(id),
  name TEXT NOT NULL,
  slug TEXT NOT NULL UNIQUE,
  launch_year INT,
  status TEXT NOT NULL DEFAULT 'live' CHECK (status IN ('live','discontinued','upcoming')),
  chipset TEXT NOT NULL DEFAULT '',
  display TEXT NOT NULL DEFAULT '',
  battery TEXT NOT NULL DEFAULT '',
  main_camera TEXT NOT NULL DEFAULT '',
  ram_storage_variants TEXT NOT NULL DEFAULT '',
  source_url TEXT NOT NULL DEFAULT '',
  checked_at DATE,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (brand_id, name)
);

CREATE TABLE IF NOT EXISTS variants (
  id SERIAL PRIMARY KEY,
  model_id INT NOT NULL REFERENCES models(id) ON DELETE CASCADE,
  variant TEXT NOT NULL,
  official_price_bdt INT CHECK (official_price_bdt IS NULL OR official_price_bdt > 0),
  unofficial_price_bdt INT CHECK (unofficial_price_bdt IS NULL OR unofficial_price_bdt > 0),
  source_url TEXT NOT NULL DEFAULT '',
  checked_at DATE,
  UNIQUE (model_id, variant)
);

-- Append-only: never UPDATE or DELETE rows here; a new price is a new row.
CREATE TABLE IF NOT EXISTS price_history (
  id SERIAL PRIMARY KEY,
  model_id INT NOT NULL REFERENCES models(id) ON DELETE CASCADE,
  variant TEXT NOT NULL DEFAULT '',
  official_price_bdt INT,
  unofficial_price_bdt INT,
  source_url TEXT NOT NULL DEFAULT '',
  recorded_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS guides (
  id SERIAL PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  body TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL DEFAULT 'draft' CHECK (status IN ('draft','published')),
  views INT NOT NULL DEFAULT 0,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS lists (
  id SERIAL PRIMARY KEY,
  slug TEXT NOT NULL UNIQUE,
  title TEXT NOT NULL,
  kind TEXT NOT NULL DEFAULT 'budget' CHECK (kind IN ('budget','best','featured')),
  max_price_bdt INT,
  position INT NOT NULL DEFAULT 0
);

CREATE TABLE IF NOT EXISTS list_items (
  list_id INT NOT NULL REFERENCES lists(id) ON DELETE CASCADE,
  model_id INT NOT NULL REFERENCES models(id) ON DELETE CASCADE,
  position INT NOT NULL DEFAULT 0,
  PRIMARY KEY (list_id, model_id)
);

CREATE TABLE IF NOT EXISTS upcoming (
  id SERIAL PRIMARY KEY,
  model_id INT REFERENCES models(id) ON DELETE SET NULL,
  name TEXT NOT NULL,
  brand TEXT NOT NULL DEFAULT '',
  expected_date TEXT NOT NULL DEFAULT '',
  price_range TEXT NOT NULL DEFAULT '',
  alert_count INT NOT NULL DEFAULT 0,
  status TEXT NOT NULL DEFAULT 'expected' CHECK (status IN ('expected','live')),
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS media (
  id SERIAL PRIMARY KEY,
  model_id INT REFERENCES models(id) ON DELETE CASCADE,
  filename TEXT NOT NULL,
  alt TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS users (
  id SERIAL PRIMARY KEY,
  username TEXT NOT NULL UNIQUE,
  password_hash TEXT NOT NULL,
  role TEXT NOT NULL DEFAULT 'editor' CHECK (role IN ('super_admin','editor','writer')),
  failed_attempts INT NOT NULL DEFAULT 0,
  locked_until TIMESTAMPTZ,
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Sessions: one long-lived token per login, shared by all tabs (same cookie).
-- NO per-request token rotation: that is the PetBillu bug (two tabs refreshing at
-- once = loser treated as theft, whole family revoked). Sliding expiry only.
CREATE TABLE IF NOT EXISTS sessions (
  id SERIAL PRIMARY KEY,
  token_hash TEXT NOT NULL UNIQUE,
  user_id INT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  user_agent TEXT NOT NULL DEFAULT '',
  ip TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
  expires_at TIMESTAMPTZ NOT NULL,
  last_seen TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS activity_log (
  id SERIAL PRIMARY KEY,
  user_id INT REFERENCES users(id) ON DELETE SET NULL,
  action TEXT NOT NULL,
  detail TEXT NOT NULL DEFAULT '',
  created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS settings (
  key TEXT PRIMARY KEY,
  value TEXT NOT NULL DEFAULT ''
);

CREATE INDEX IF NOT EXISTS idx_models_brand ON models(brand_id);
CREATE INDEX IF NOT EXISTS idx_models_status ON models(status);
CREATE INDEX IF NOT EXISTS idx_models_slug ON models(slug);
CREATE INDEX IF NOT EXISTS idx_models_name_trgm ON models USING gin (name gin_trgm_ops);
CREATE INDEX IF NOT EXISTS idx_variants_model ON variants(model_id);
CREATE INDEX IF NOT EXISTS idx_price_history_model ON price_history(model_id, recorded_at DESC);
CREATE INDEX IF NOT EXISTS idx_guides_slug ON guides(slug);
CREATE INDEX IF NOT EXISTS idx_activity_created ON activity_log(created_at DESC);
