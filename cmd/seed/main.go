// Command seed imports the verified catalogue CSVs into PostgreSQL.
// Usage: go run ./cmd/seed [--reset]
// It never invents a price: empty CSV price fields stay NULL.
// Source CSVs (default): ~/workspace/your_files/phone-bd-catalogue-2000/
package main

import (
	"database/sql"
	"encoding/csv"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"phonepricebd/internal/auth"
	"phonepricebd/internal/store"
)

func atoiPtr(s string) *int {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	n, err := strconv.Atoi(strings.ReplaceAll(s, ",", ""))
	if err != nil {
		return nil
	}
	return &n
}

func parseDate(s string) sql.NullTime {
	s = strings.TrimSpace(s)
	if s == "" {
		return sql.NullTime{}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: t, Valid: true}
}

func main() {
	reset := flag.Bool("reset", false, "truncate tables before import")
	seedDir := flag.String("dir", os.Getenv("SEED_DIR"), "catalogue directory")
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	flag.Parse()
	if *seedDir == "" {
		home, _ := os.UserHomeDir()
		*seedDir = filepath.Join(home, "workspace/your_files/phone-bd-catalogue-2000")
	}
	if *dsn == "" {
		*dsn = "postgres://phonepricebd:phonepricebd@localhost:5432/phonepricebd?sslmode=disable"
	}
	db, err := sql.Open("postgres", *dsn)
	if err != nil {
		log.Fatal(err)
	}
	defer db.Close()
	if err := db.Ping(); err != nil {
		log.Fatalf("postgres not reachable (%s): %v", *dsn, err)
	}
	if *reset {
		for _, t := range []string{"price_history", "variants", "models", "brands", "guides", "lists", "list_items", "upcoming"} {
			if _, err := db.Exec("TRUNCATE " + t + " RESTART IDENTITY CASCADE"); err != nil {
				log.Fatal(err)
			}
		}
	}

	// --- models ---
	// The catalogue is phones: ensure the phones category exists (migration
	// 003 seeds it too) and file every imported model under it. Future
	// catalogues (laptops, accessories, ...) import under their own
	// category the same way — the category is data, not code.
	if _, err := db.Exec(`INSERT INTO categories(name, slug, plural_name, sort_order)
		VALUES ('Phones','phones','Mobile Phones',10) ON CONFLICT (slug) DO NOTHING`); err != nil {
		log.Fatalf("ensure phones category: %v", err)
	}
	var phonesCategoryID int
	if err := db.QueryRow(`SELECT id FROM categories WHERE slug='phones'`).Scan(&phonesCategoryID); err != nil {
		log.Fatalf("phones category id: %v", err)
	}
	f, err := os.Open(filepath.Join(*seedDir, "phone-bd-catalogue.csv"))
	if err != nil {
		log.Fatal(err)
	}
	defer f.Close()
	r := csv.NewReader(f)
	rows, err := r.ReadAll()
	if err != nil {
		log.Fatal(err)
	}
	brandIDs := map[string]int{}
	modelIDs := map[string]int{} // slug -> id
	modelCount, liveCount := 0, 0
	for i, row := range rows[1:] {
		if len(row) < 13 {
			log.Fatalf("catalogue row %d: %d columns", i+2, len(row))
		}
		brand, model := strings.TrimSpace(row[0]), strings.TrimSpace(row[1])
		year, _ := strconv.Atoi(strings.TrimSpace(row[2]))
		status := strings.TrimSpace(row[3])
		if status != "live" && status != "discontinued" {
			status = "discontinued"
		}
		bid, ok := brandIDs[brand]
		if !ok {
			err := db.QueryRow(`INSERT INTO brands(name, slug) VALUES ($1,$2)
				ON CONFLICT (name) DO UPDATE SET name=EXCLUDED.name RETURNING id`, brand, store.Slugify(brand)).Scan(&bid)
			if err != nil {
				log.Fatalf("brand %s: %v", brand, err)
			}
			brandIDs[brand] = bid
		}
		slug := store.ModelSlug(brand, model)
		// Slug collisions: "P40 Pro+" and "P40 Pro" slugify identically.
		// Suffix with -2, -3, ... when the slug belongs to a different model.
		for i := 2; ; i++ {
			var owner string
			err := db.QueryRow(`SELECT brand_id::text || '/' || name FROM models WHERE slug=$1`, slug).Scan(&owner)
			if err != nil {
				break // slug free (sql.ErrNoRows) — use it
			}
			if owner == fmt.Sprintf("%d/%s", bid, model) {
				break // same model re-seeding
			}
			slug = fmt.Sprintf("%s-%d", store.ModelSlug(brand, model), i)
		}
		var mid int
		err := db.QueryRow(`INSERT INTO models(brand_id, name, slug, launch_year, status, category_id, chipset, display, battery, main_camera, ram_storage_variants, source_url, checked_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)
			ON CONFLICT (brand_id, name) DO UPDATE SET slug=EXCLUDED.slug, launch_year=EXCLUDED.launch_year,
			status=EXCLUDED.status, category_id=EXCLUDED.category_id, chipset=EXCLUDED.chipset, display=EXCLUDED.display, battery=EXCLUDED.battery,
			main_camera=EXCLUDED.main_camera, ram_storage_variants=EXCLUDED.ram_storage_variants,
			source_url=EXCLUDED.source_url, checked_at=EXCLUDED.checked_at RETURNING id`,
			bid, model, slug, year, status, phonesCategoryID, row[5], row[6], row[7], row[8], row[4], row[11], parseDate(row[12])).Scan(&mid)
		if err != nil {
			log.Fatalf("model %s %s: %v", brand, model, err)
		}
		modelIDs[slug] = mid
		modelCount++
		if status == "live" {
			liveCount++
		}
	}

	// --- variants (price rows only; blank prices stay NULL only if a row exists) ---
	vf, err := os.Open(filepath.Join(*seedDir, "variant_prices.csv"))
	if err != nil {
		log.Fatal(err)
	}
	defer vf.Close()
	vr := csv.NewReader(vf)
	vrows, err := vr.ReadAll()
	if err != nil {
		log.Fatal(err)
	}
	variantCount, histCount := 0, 0
	for i, row := range vrows[1:] {
		if len(row) < 7 {
			log.Fatalf("variant row %d: %d columns", i+2, len(row))
		}
		// Resolve by brand+name, NEVER by slug: "P40 Pro+" slugifies to the
		// same slug as "P40 Pro" (its DB slug is huawei-p40-pro-2), so a
		// slug lookup would attribute Pro+ variants to the base model.
		var mid int
		err := db.QueryRow(`SELECT m.id FROM models m JOIN brands b ON b.id=m.brand_id WHERE b.name=$1 AND m.name=$2`,
			strings.TrimSpace(row[0]), strings.TrimSpace(row[1])).Scan(&mid)
		if err != nil {
			log.Printf("WARN variant %d: model not found %s %s — skipped", i+2, row[0], row[1])
			continue
		}
		off, unoff := atoiPtr(row[3]), atoiPtr(row[4])
		if _, err := db.Exec(`INSERT INTO variants(model_id, variant, official_price_bdt, unofficial_price_bdt, source_url, checked_at)
			VALUES ($1,$2,$3,$4,$5,$6) ON CONFLICT (model_id, variant) DO UPDATE SET
			official_price_bdt=EXCLUDED.official_price_bdt, unofficial_price_bdt=EXCLUDED.unofficial_price_bdt,
			source_url=EXCLUDED.source_url, checked_at=EXCLUDED.checked_at`,
			mid, strings.TrimSpace(row[2]), off, unoff, row[5], parseDate(row[6])); err != nil {
			log.Fatalf("variant %d: %v", i+2, err)
		}
		variantCount++
		// Seed price_history with the verified price as the first (append-only) point.
		if off != nil || unoff != nil {
			if _, err := db.Exec(`INSERT INTO price_history(model_id, variant, official_price_bdt, unofficial_price_bdt, source_url, recorded_at)
				SELECT $1,$2,$3,$4,$5,$6 WHERE NOT EXISTS (SELECT 1 FROM price_history WHERE model_id=$1 AND variant=$2)`,
				mid, strings.TrimSpace(row[2]), off, unoff, row[5], parseDate(row[6]).Time); err != nil {
				log.Fatalf("history %d: %v", i+2, err)
			}
			histCount++
		}
	}

	// --- seed guides (English, BTRC/NEIR + buying guides) ---
	guides := []struct{ slug, title, body string }{
		{"btrc-neir-imei-check", "How to Check IMEI and BTRC Registration (NEIR)",
			"Dial *#06# to see your phone's 15-digit IMEI. Send an SMS with the text KYD <IMEI> to 16002 to check whether the handset is registered with BTRC. An officially imported phone is BTRC-registered and carries brand warranty; an unofficial (grey-market) phone is cheaper but carries shop warranty only and may face NEIR restrictions. Always match the IMEI on the box with the IMEI on the phone before paying."},
		{"official-vs-unofficial-price", "Official vs Unofficial Price in Bangladesh — What Is the Difference?",
			"Official price is the price of a BTRC-registered handset sold by the brand or an authorised reseller, with brand warranty. Unofficial price is the grey-market price from Bashundhara City or Jamuna Future Park shops: cheaper, usually with shop warranty only. On this site the two prices are always shown separately, per variant, with the source and the date the price was last checked."},
		{"buying-used-phone-checklist", "Buying a Used Phone in Bangladesh — Checklist",
			"Check the IMEI with BTRC (KYD to 16002), test the display, battery health, cameras and all ports, confirm the phone is not stolen or carrier-locked, and get a written receipt with the IMEI. Compare the used price with the discontinued archive on this site before you pay."},
		{"how-prices-are-checked", "How Prices on This Site Are Checked",
			"The top 50 models are re-checked weekly, the next 150 fortnightly, and the rest monthly. Unofficial prices are the common price across 2–3 established shops, never the single cheapest outlier. Every price stores its source and checked date, and price history is append-only so a drop or rise is always provable."},
	}
	for _, g := range guides {
		if _, err := db.Exec(`INSERT INTO guides(slug, title, body, status) VALUES ($1,$2,$3,'published')
			ON CONFLICT (slug) DO UPDATE SET title=EXCLUDED.title, body=EXCLUDED.body, status='published'`, g.slug, g.title, g.body); err != nil {
			log.Fatal(err)
		}
	}

	// --- seed lists ---
	lists := []struct {
		slug, title, kind string
		max               int
	}{
		{"under-15000", "Best Phones Under ৳15,000", "budget", 15000},
		{"under-20000", "Best Phones Under ৳20,000", "budget", 20000},
		{"under-30000", "Best Phones Under ৳30,000", "budget", 30000},
		{"under-50000", "Best Phones Under ৳50,000", "budget", 50000},
		{"best-camera", "Best Camera Phones", "best", 0},
		{"best-battery", "Best Battery Phones", "best", 0},
	}
	for i, l := range lists {
		var lid int
		err := db.QueryRow(`INSERT INTO lists(slug, title, kind, max_price_bdt, position) VALUES ($1,$2,$3,$4,$5)
			ON CONFLICT (slug) DO UPDATE SET title=EXCLUDED.title RETURNING id`, l.slug, l.title, l.kind, nullableInt(l.max), i).Scan(&lid)
		if err != nil {
			log.Fatal(err)
		}
		if l.max > 0 {
			// Top 12 live models under the cap, by cheapest official/unofficial price.
			rows, err := db.Query(`SELECT m.id FROM models m JOIN variants v ON v.model_id=m.id
				WHERE m.status='live' AND (v.official_price_bdt <= $1 OR v.unofficial_price_bdt <= $1)
				GROUP BY m.id ORDER BY MIN(COALESCE(v.official_price_bdt, v.unofficial_price_bdt)) ASC LIMIT 12`, l.max)
			if err != nil {
				log.Fatal(err)
			}
			pos := 0
			for rows.Next() {
				var mid int
				_ = rows.Scan(&mid)
				pos++
				_, _ = db.Exec(`INSERT INTO list_items(list_id, model_id, position) VALUES ($1,$2,$3)
					ON CONFLICT DO NOTHING`, lid, mid, pos)
			}
			rows.Close()
		}
	}

	// --- default settings + admin user (password must be changed via env ADMIN_PASSWORD on first run) ---
	_, _ = db.Exec(`INSERT INTO settings(key,value) VALUES
		('site_name','ByteFlyo Shop'),('site_tagline','Bangladesh phone prices — official & unofficial, verified'),
		('ads_enabled','false'),('maintenance','false')
		ON CONFLICT (key) DO NOTHING`)
	adminPass := os.Getenv("ADMIN_PASSWORD")
	if adminPass == "" {
		adminPass = "admin123-change-me"
		fmt.Println("WARN: no ADMIN_PASSWORD set; default admin password is admin123-change-me — change it on first login")
	}
	hash, err := auth.HashPassword(adminPass)
	if err != nil {
		log.Fatal(err)
	}
	_, err = db.Exec(`INSERT INTO users(username, password_hash, role) VALUES ('admin',$1,'super_admin')
		ON CONFLICT (username) DO NOTHING`, hash)
	if err != nil {
		log.Fatal(err)
	}

	fmt.Printf("SEED OK: brands=%d models=%d (live=%d) variants=%d price_history_seed=%d guides=%d lists=%d\n",
		len(brandIDs), modelCount, liveCount, variantCount, histCount, len(guides), len(lists))
}

func nullableInt(n int) *int {
	if n == 0 {
		return nil
	}
	return &n
}
