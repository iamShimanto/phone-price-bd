# ByteFlyo Shop — Go + HTML + HTMX

**ByteFlyo Shop** is the brand shown on the site (byteflyo.shop). The
site's content is the Bangladesh phone price catalogue: server-side
rendered Go (`html/template` + HTMX + Alpine.js), PostgreSQL, Tailwind
via CDN + custom design tokens. No Node runtime, no paid services.
Single binary.

## Data

- 2,461 models (484 live, 1,977 discontinued), 34 brands
- 819 variant price rows (470 live models), prices verified Dec 2026
- Prices are NEVER invented: a blank price is NULL and renders as
  "Price on request" (live) or "Discontinued — no live price".
- Price history is append-only.

Source files (do not edit in place; they are the verified catalogue):
`~/workspace/your_files/phone-bd-catalogue-2000/phone-bd-catalogue.csv`
`~/workspace/your_files/phone-bd-catalogue-2000/variant_prices.csv`

## Quick start (local)

```bash
# 1. PostgreSQL (first time on a fresh VM; script is idempotent)
./scripts/setup-postgres.sh

# 2. Configure (copy and edit; never commit real secrets)
cp .env.example .env

# 3. Schema + seed (verifies counts)
go run ./cmd/seed --reset

# 4. Run
go run ./cmd/server
# or: ./scripts/run.sh
```

Open http://localhost:8080 — home, a model page e.g.
`/phone/samsung-galaxy-a56-5g`, admin at `/admin/login`
(default admin `admin` / `ADMIN_PASSWORD` from `.env`, change on first login).

## Tests

```bash
go test ./...
go vet ./...
```

## Images (R2)

Model images live in `phone_images` (`migrations/002_images.sql`); the
storage layer is `internal/images` (see its file header for the quality
rules). Variants per upload:

- `original/` — the uploaded file, kept as-is (never re-encoded).
- `large/` — max 1400px wide, WebP q88, Lanczos resize + light sharpen.
- `medium/` — max 800px wide, WebP q85.
- `thumb/` — max 320px wide, WebP q80.

No upscaling: a size is only generated when the original is wider than
that size. A WebP source that already fits a target size is never
re-encoded — the stored original bytes serve that size. Uploads accept
JPEG/PNG/WebP only, max 10 MB.

Environment (see `.env.example`):

| Var | Meaning |
|---|---|
| `R2_ACCOUNT_ID` | Cloudflare account ID (endpoint `<id>.r2.cloudflarestorage.com`) |
| `R2_BUCKET` | R2 bucket name |
| `R2_PUBLIC_URL` | Public base URL for serving, e.g. `https://img.example.com` |
| `R2_ACCESS_KEY_ID` / `R2_SECRET_ACCESS_KEY` | R2 API token credentials |
| `STORAGE=local` | Dev only: store under `web/static/uploads/`, served at `/static/uploads/` |

When all 5 R2 vars are set, R2 is used. When `STORAGE=local`, local disk
is used (dev only — production uses R2). Otherwise startup errors: live
R2 upload needs Sir's R2 keys, which do not exist in this environment.

## Categories — the site is NOT phones-only

v1 launches with phones only, but the catalogue is category-extensible
(migration `003_categories.sql`):

- `categories` table — one row per category. v1 seeds only `phones`.
  Adding laptops / PC accessories / anything else is **one INSERT row**,
  then a data import. No schema, route or template change.
- `models.category_id` + `models.specs JSONB` — generic per-category specs
  (e.g. laptop CPU/RAM/Storage). Phone columns (chipset/display/battery/
  camera) stay for phones; `Model.SpecList()` renders generic specs when
  present and falls back to the phone columns otherwise.
- URLs: `/phone/{slug}` stays canonical for phones; every other category
  uses the generic `/product/{slug}` (`Model.CanonicalPath()`). Category
  hub: `/category/{slug}` — one handler + template for all categories.
- Images live in `product_images` (renamed from `phone_images`).
- Admin → model edit has a category picker + a generic specs textarea
  ("Label: value" per line). Compare renders the union of the selected
  products' spec labels, so it works across categories too.

To add a category later: `INSERT INTO categories ...`, import its models
with that `category_id` (seed takes the category from its own data), and
optionally add its lists. Nothing else.

## Deploy

- Domain: **byteflyo.shop** (apex + www → Malaysia VPS 72.60.233.97).
- Target: Malaysia VPS, single binary + PostgreSQL + nginx, Cloudflare free.
- `scripts/deploy.sh` — git pull → build → restart service (see the
  deploy section in `docs/BUILD_REPORT.md`).

## Layout

- `cmd/server` — HTTP server, routing, middleware (security headers, rate limit, logging, graceful shutdown)
- `cmd/seed` — CSV → PostgreSQL importer (counts verified on every run)
- `internal/store` — PostgreSQL data layer
- `internal/auth` — admin sessions (one long-lived token per login, never rotated per request — see auth.go)
- `internal/handlers` — public + admin handlers, templates
- `web/templates` — 23 templates (10 public + 13 admin/login)
- `migrations/001_schema.sql` — schema
