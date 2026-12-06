# Phone Price BD — Build Report

**Date:** 2026-12-06 (Asia/Dhaka) · **Status: COMPLETE locally** · **No live deploy, no domain bought, no VPS change.**

## Repo
`~/workspace/phone-price-bd/` — Go 1.26 + `html/template` SSR + HTMX + Alpine.js + PostgreSQL 16 + Tailwind-style CSS (hand-written, system fonts, no Google Fonts CDN).

## Locked decisions honoured
- English-based only; prices in BDT; official vs unofficial never merged.
- Admin = full A–Z control; instant messages = toasts, never inline banners.
- Auth: one long-lived session token per login, shared by all tabs, sliding 7-day expiry — never rotated per request (PetBillu multi-tab logout bug deliberately not repeated). 5 failed logins = 15-min lockout.
- No prices/specs invented. Blank price = "Price on request".

## Verified counts (independent SQL, 2026-12-06)
| Thing | Count |
|---|---|
| Brands | 34 |
| Models | 2,461 (live 484, discontinued 1,977) |
| Variant rows | 819 (distinct priced models 459 = 470 live-priced − 11 zero-row models) |
| price_history rows | 819 (append-only) |
| Guides (English) | 4 · Lists | 6 (top-12 items each) |
| Admin user | 1 (`admin`; change `ADMIN_PASSWORD` from the seed default before any use) |
| Images | **78** on **23 models** (all 23 have ≥2; 0 have exactly 1); **2,438 models have 0 images**; exactly 1 primary per seeded model |

## What is built
- **Phase 1 — schema + seed:** `migrations/001_schema.sql` (brands, models, variants, append-only price_history, guides, lists, upcoming, media, users, sessions, activity_log, settings; pg_trgm). Seed reconciles exactly 2,461 / 819. Slug-collision bug fixed (`huawei-p40-pro-2` etc.).
- **Phase 2 — public site:** Home, Model (HTMX variant switch, per-variant price history, official/unofficial split, Product/Offer schema), Brand index + pages, Budget lists, Search + fragment, Compare (up to 3), Upcoming + alert, Guides, About/Contact/Privacy, auto sitemap, `/health`. Template errors render a clean 500, never a truncated 200.
- **Phase 3 — admin (23 templates: P1–P10 public + A0–A12 admin/login):** Dashboard, Models, Model add/edit, Prices + price detail (RecordPrice-only changes), Brands, Lists/Featured, Upcoming, Guides + guide edit, Media, Users & roles (super_admin-only, own-account guards), Settings, Activity log. CSRF on every mutating form; roles writer/editor/super_admin.
- **Phase 4 — price-check queue:** `StaleModels` (live models unchecked > 7 days) + dashboard queue alert. **Auto-expiry job for discontinued: NOT built** — open item.
- **Images (R2-ready, local-dev stub live):** `migrations/002_images.sql` (`phone_images` + one-primary-per-model partial unique index); `internal/images` — R2 via minio-go S3 endpoint when all 5 env vars set, else local stub under `web/static/uploads/` (clearly flagged DEV ONLY). Quality: Lanczos3 resize, light 3×3 sharpen after downscale, WebP large q88 / medium q85 / thumb q80, original kept in R2, never re-encode an already-WebP at lower quality, never upscale. Admin upload = two-step preview → confirm with before/after (original vs processed sizes, bytes, quality, dimensions) and a 15-min HMAC preview token.
- **Image seed (top 30 live models):** `cmd/seed-images/main.go` (re-runnable, skips seeded unless `--force`) + `manifest.json` + `docs/image-seed-report.md`. **23 models / 78 images, 0 failures**, every image from a brand-official page with `source_url` recorded; every candidate visually verified on a contact sheet first. 7 of the 30 have 0 images (see below).

## Live local proof (server :8080, 2026-12-06)
- `go vet ./...` clean, `go test ./...` all packages pass, `go build` OK (13.7 MB binary).
- Home / model / brands / brand / budget / search / compare / upcoming / guides / guide / about / contact / privacy / sitemap / health / admin-login all 200; unknown model 404; unauthenticated `/admin*` 303 → login.
- Gallery verified: Samsung Galaxy A56 5G page serves primary + 3 thumbnails ("3 photos"), large WebP 200, thumb 200, srcset 320w/800w/1400w. Screenshot: `docs/proof/model-gallery.png`.
- Admin upload end-to-end verified live: preview 200 (original vs processed shown) → confirm 303 (DB row + files written) → delete 303 (DB row + all sizes + original removed). DB back to exactly 78 images after the test.
- Screenshots: `docs/proof/home-desktop.png`, `home-mobile.png`, `model-desktop.png`, `admin-login.png`, `model-gallery.png`.

## Bugs found and fixed during final verification
1. **Preview sweep deleted its own new dir (500 on upload preview):** `sweepExpiredPreviews()` ran after `MkdirAll` but before `meta.json` was written, so it treated the brand-new dir as unreadable and removed it. Fixed by sweeping before creating the dir.
2. **Multipart CSRF 403:** `checkCSRF` used only `r.ParseForm()`, which does not surface multipart fields into `r.Form` — a multipart POST with a byte-identical token still 403'd (verified live). Fixed: parse multipart explicitly in `checkCSRF`. Browser forms are urlencoded and were unaffected; the upload handler already parsed multipart first.
3. **`serverError` swallowed errors:** it discarded the error and logged nothing — the two bugs above were undebuggable until logging was added. Fixed: `slog.Error` with path + error.

## Caveats / honest limits
- **R2 is NOT live-tested** — no R2 credentials exist in this environment. The R2 code path is complete and config-tested only; live upload needs Sir's 5 R2 env vars. Local images live under `web/static/uploads/` (32 MB, dev only).
- **A56 gallery photo renders small inside a large frame:** its Samsung source is a 330 px thumbnail; the pipeline correctly refuses to upscale, so it shows at native size. Larger-source models fill the frame.
- **7 of the top 30 have 0 images:** Sony Xperia 1 VI (all official Sony pages 403 to this VM; left empty, no retailer image used). **6 are not in the catalogue at all** — realme 14 Pro 5G, Infinix HOT 50 5G, OPPO Reno 14 5G, Walton Primo S9, Symphony Helio 60, Lava Blaze 5G — popular live models missing from the 2,461-row catalogue. Catalogue gap, needs Sir's call on whether to add them.
- BhaloPhone is the primary source for 443 of 819 variant rows — concentration risk; top-50 spot-check against a second retailer recommended before launch.
- Template count is 23, not the 22 in the original order (sample actually contains P1–P10 + A0–A12). Merge-or-keep needs Sir's call.
- 27 models recommended for discontinuation (14 blank-price + 13 last-listed/out-of-stock) — status NOT changed, Sir's call. 11 zero-variant-row models listed "price on request" — Sir's call whether to move them to discontinued.
- Seed admin password is the documented default `admin123-change-me` — must be changed before any use.

## Not done
- Auto-expiry/discontinued scheduled job (Phase 4 remainder).
- R2 live upload (blocked on Sir's keys).
- Live deploy / domain / VPS (explicitly forbidden without Sir's go for that exact change).

## Decisions owed by Sir
Domain name (NOT decided, NOT bought — candidates checked: phonekoto.com, phonedekhi.com, damjanun.com, phonerkhobor.com, mobilepricedhaka.com, phonecomparebd.com, phonepulsebd.com, mobilemintbd.com, pricepointbd.com, phoneversebd.com, mobilemeterbd.com, phoneradarbd.com, all ~$12.08/yr); R2 keys (5 env vars); the 27-model discontinuation call; the 11 zero-row models; 23-vs-22 templates; `ram_storage_variants` clean-up + 4 found-but-unlisted variants (Zenfone 10 16/256 ৳99,990, Helio 55 8/128 ৳16,999, Helio 62 6/128 ৳18,999, Power 80 6/128 ৳18,490); top-50 price spot-check; whether to add the 6 missing live models to the catalogue.

## Categories — the site is NOT phones-only (2026-12-06)

Sir's scope: the site will later cover laptops, PC accessories and
everything else under ByteFlyo Shop. Migration `003_categories.sql`
makes the catalogue category-extensible with no rewrite needed later:

- `categories` table (v1 seeds only `phones`); a new category is one
  INSERT row + data import.
- `models.category_id` + `models.specs JSONB` (generic specs, e.g. laptop
  CPU/RAM/Storage); phone columns stay for phones; `Model.SpecList()`
  renders generic specs when present, phone columns otherwise.
- URLs: `/phone/{slug}` stays canonical for phones; other categories use
  `/product/{slug}` (`Model.CanonicalPath()`); hub `/category/{slug}`.
- `phone_images` renamed to `product_images`; compare renders the union
  of the selected products' spec labels.
- Verified locally 2026-12-06: a test laptop (Lenovo ThinkPad T14,
  category `laptops`, specs JSONB) rendered on `/product/…`,
  `/category/laptops`, compare (CPU/Chipset/RAM/Storage/Display rows) and
  the sitemap; phone pages render exactly as before. Test rows deleted
  afterwards — local DB back to 2,461 models / 1 category / 819 variants.
- NO laptop/accessory data was added. What adding one later takes: one
  `INSERT INTO categories`, a data import with that `category_id`, and
  optionally its lists. Nothing else.

## How to run locally
```bash
bash scripts/setup-postgres.sh   # creates DB + applies 001 + 002 + 003 (re-runnable after VM restarts)
go run ./cmd/seed                # imports CSVs (2,461 models, 819 variants)
go run ./cmd/seed-images         # seeds official images for top 30 (skips seeded)
cp .env.example .env             # set ADMIN_PASSWORD + DATABASE_URL; STORAGE=local for dev
go run ./cmd/server              # :8080 — /health, / , /phone/<slug>, /admin
go test ./...
```
