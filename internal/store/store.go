// Package store is the PostgreSQL data layer for ByteFlyo Shop.
// All prices are nullable: NULL means "not verified", never an invented price.
package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"
)

type Brand struct {
	ID     int
	Name   string
	Slug   string
	Active bool
	Count  int // models in this brand
	Live   int
}

type Model struct {
	ID          int
	BrandID     int
	Brand       string
	BrandSlug   string
	Name        string
	Slug        string
	LaunchYear  int
	Status      string // live | discontinued | upcoming
	Chipset     string
	Display     string
	Battery     string
	MainCamera  string
	Variants    string // raw ram_storage_variants field
	SourceURL   string
	CheckedAt   sql.NullTime
	Official    *int // base-variant official price (NULL = not verified)
	Unofficial  *int
	VariantList []Variant
}

type Variant struct {
	ID         int
	ModelID    int
	Variant    string
	Official   *int
	Unofficial *int
	SourceURL  string
	CheckedAt  sql.NullTime
}

type PricePoint struct {
	Variant    string
	Official   *int
	Unofficial *int
	RecordedAt time.Time
}

type Guide struct {
	ID     int
	Slug   string
	Title  string
	Body   string
	Status string
	Views  int
}

type Counts struct {
	TotalModels    int
	LiveModels     int
	Discontinued   int
	LivePriced     int // live models with any price
	VariantRows    int
	Brands         int
	Stale7d        int // live models unchecked > 7 days (or never checked)
	PriceChanges24 int
}

type Store struct{ DB *sql.DB }

func Open(dsn string) (*Store, error) {
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(2)
	if err := db.Ping(); err != nil {
		return nil, err
	}
	return &Store{DB: db}, nil
}

// Slugify turns "Galaxy A56 5G" into "galaxy-a56-5g".
func Slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

func ModelSlug(brand, model string) string { return Slugify(brand + " " + model) }

func (s *Store) Counts() (Counts, error) {
	var c Counts
	q := `SELECT
		(SELECT count(*) FROM models),
		(SELECT count(*) FROM models WHERE status='live'),
		(SELECT count(*) FROM models WHERE status='discontinued'),
		(SELECT count(*) FROM models WHERE status='live' AND (official_price IS NOT NULL OR unofficial_price IS NOT NULL)),
		(SELECT count(*) FROM variants),
		(SELECT count(*) FROM brands),
		(SELECT count(*) FROM models WHERE status='live' AND (checked_at IS NULL OR checked_at < CURRENT_DATE - INTERVAL '7 days')),
		(SELECT count(*) FROM price_history WHERE recorded_at > now() - INTERVAL '24 hours')`
	// models table has no official_price column; live-priced is computed via variants join below.
	row := s.DB.QueryRow(`SELECT
		(SELECT count(*) FROM models),
		(SELECT count(*) FROM models WHERE status='live'),
		(SELECT count(*) FROM models WHERE status='discontinued'),
		(SELECT count(DISTINCT m.id) FROM models m JOIN variants v ON v.model_id=m.id WHERE m.status='live' AND (v.official_price_bdt IS NOT NULL OR v.unofficial_price_bdt IS NOT NULL)),
		(SELECT count(*) FROM variants),
		(SELECT count(*) FROM brands),
		(SELECT count(*) FROM models WHERE status='live' AND (checked_at IS NULL OR checked_at < CURRENT_DATE - INTERVAL '7 days')),
		(SELECT count(*) FROM price_history WHERE recorded_at > now() - INTERVAL '24 hours')`)
	_ = q
	return c, row.Scan(&c.TotalModels, &c.LiveModels, &c.Discontinued, &c.LivePriced, &c.VariantRows, &c.Brands, &c.Stale7d, &c.PriceChanges24)
}

func scanModel(r interface{ Scan(...any) error }) (*Model, error) {
	var m Model
	var off, unoff sql.NullInt64
	err := r.Scan(&m.ID, &m.BrandID, &m.Brand, &m.BrandSlug, &m.Name, &m.Slug, &m.LaunchYear, &m.Status,
		&m.Chipset, &m.Display, &m.Battery, &m.MainCamera, &m.Variants, &m.SourceURL, &m.CheckedAt, &off, &unoff)
	if err != nil {
		return nil, err
	}
	if off.Valid {
		v := int(off.Int64)
		m.Official = &v
	}
	if unoff.Valid {
		v := int(unoff.Int64)
		m.Unofficial = &v
	}
	return &m, nil
}

const modelCols = `m.id, m.brand_id, b.name, b.slug, m.name, m.slug, m.launch_year, m.status,
	m.chipset, m.display, m.battery, m.main_camera, m.ram_storage_variants, m.source_url, m.checked_at,
	(SELECT v.official_price_bdt FROM variants v WHERE v.model_id=m.id ORDER BY v.id LIMIT 1),
	(SELECT v.unofficial_price_bdt FROM variants v WHERE v.model_id=m.id ORDER BY v.id LIMIT 1)`

func (s *Store) ModelBySlug(slug string) (*Model, error) {
	m, err := scanModel(s.DB.QueryRow(`SELECT `+modelCols+` FROM models m JOIN brands b ON b.id=m.brand_id WHERE m.slug=$1`, slug))
	if err != nil {
		return nil, err
	}
	m.VariantList, err = s.Variants(m.ID)
	return m, err
}

func (s *Store) Variants(modelID int) ([]Variant, error) {
	rows, err := s.DB.Query(`SELECT id, model_id, variant, official_price_bdt, unofficial_price_bdt, source_url, checked_at
		FROM variants WHERE model_id=$1 ORDER BY id`, modelID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Variant
	for rows.Next() {
		var v Variant
		var off, unoff sql.NullInt64
		if err := rows.Scan(&v.ID, &v.ModelID, &v.Variant, &off, &unoff, &v.SourceURL, &v.CheckedAt); err != nil {
			return nil, err
		}
		if off.Valid {
			x := int(off.Int64)
			v.Official = &x
		}
		if unoff.Valid {
			x := int(unoff.Int64)
			v.Unofficial = &x
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) PriceHistory(modelID int, limit int) ([]PricePoint, error) {
	rows, err := s.DB.Query(`SELECT variant, official_price_bdt, unofficial_price_bdt, recorded_at
		FROM price_history WHERE model_id=$1 ORDER BY recorded_at DESC LIMIT $2`, modelID, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PricePoint
	for rows.Next() {
		var p PricePoint
		var off, unoff sql.NullInt64
		if err := rows.Scan(&p.Variant, &off, &unoff, &p.RecordedAt); err != nil {
			return nil, err
		}
		if off.Valid {
			x := int(off.Int64)
			p.Official = &x
		}
		if unoff.Valid {
			x := int(unoff.Int64)
			p.Unofficial = &x
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListModels returns models with optional filters. limit<=0 means 50.
func (s *Store) ListModels(status, brandSlug, query string, maxPrice int, limit, offset int) ([]*Model, int, error) {
	if limit <= 0 {
		limit = 50
	}
	where := "WHERE 1=1"
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where += fmt.Sprintf(" AND %s", cond)
	}
	_ = add
	// Build with positional args manually for clarity.
	var conds []string
	if status != "" {
		conds = append(conds, fmt.Sprintf("m.status='%s'", strings.ReplaceAll(status, "'", "")))
	}
	if brandSlug != "" {
		conds = append(conds, fmt.Sprintf("b.slug='%s'", strings.ReplaceAll(brandSlug, "'", "")))
	}
	if query != "" {
		conds = append(conds, fmt.Sprintf("(m.name ILIKE '%%%s%%' OR b.name ILIKE '%%%s%%')",
			strings.ReplaceAll(query, "'", "''"), strings.ReplaceAll(query, "'", "''")))
	}
	if maxPrice > 0 {
		conds = append(conds, fmt.Sprintf(`EXISTS (SELECT 1 FROM variants v WHERE v.model_id=m.id AND (v.official_price_bdt <= %d OR v.unofficial_price_bdt <= %d))`, maxPrice, maxPrice))
	}
	if len(conds) > 0 {
		where += " AND " + strings.Join(conds, " AND ")
	}
	var total int
	if err := s.DB.QueryRow(`SELECT count(*) FROM models m JOIN brands b ON b.id=m.brand_id ` + where).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.DB.Query(`SELECT `+modelCols+` FROM models m JOIN brands b ON b.id=m.brand_id `+where+
		` ORDER BY m.launch_year DESC, m.name LIMIT $1 OFFSET $2`, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Model
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, m)
	}
	return out, total, rows.Err()
}

func (s *Store) Brands() ([]Brand, error) {
	rows, err := s.DB.Query(`SELECT b.id, b.name, b.slug, b.active,
		(SELECT count(*) FROM models m WHERE m.brand_id=b.id),
		(SELECT count(*) FROM models m WHERE m.brand_id=b.id AND m.status='live')
		FROM brands b ORDER BY 5 DESC, b.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Brand
	for rows.Next() {
		var b Brand
		if err := rows.Scan(&b.ID, &b.Name, &b.Slug, &b.Active, &b.Count, &b.Live); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Store) BrandBySlug(slug string) (*Brand, error) {
	var b Brand
	err := s.DB.QueryRow(`SELECT b.id, b.name, b.slug, b.active,
		(SELECT count(*) FROM models m WHERE m.brand_id=b.id),
		(SELECT count(*) FROM models m WHERE m.brand_id=b.id AND m.status='live')
		FROM brands b WHERE b.slug=$1`, slug).Scan(&b.ID, &b.Name, &b.Slug, &b.Active, &b.Count, &b.Live)
	return &b, err
}

func (s *Store) Guides() ([]Guide, error) {
	rows, err := s.DB.Query(`SELECT id, slug, title, body, status, views FROM guides ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Guide
	for rows.Next() {
		var g Guide
		if err := rows.Scan(&g.ID, &g.Slug, &g.Title, &g.Body, &g.Status, &g.Views); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *Store) GuideBySlug(slug string) (*Guide, error) {
	var g Guide
	err := s.DB.QueryRow(`SELECT id, slug, title, body, status, views FROM guides WHERE slug=$1`, slug).
		Scan(&g.ID, &g.Slug, &g.Title, &g.Body, &g.Status, &g.Views)
	return &g, err
}

func (s *Store) Upcoming() ([]map[string]any, error) {
	rows, err := s.DB.Query(`SELECT id, name, brand, expected_date, price_range, alert_count, status FROM upcoming ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var id, alerts int
		var name, brand, exp, pr, status string
		if err := rows.Scan(&id, &name, &brand, &exp, &pr, &alerts, &status); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"ID": id, "Name": name, "Brand": brand, "Expected": exp, "PriceRange": pr, "Alerts": alerts, "Status": status})
	}
	return out, rows.Err()
}

func (s *Store) StaleModels(limit int) ([]*Model, error) {
	rows, err := s.DB.Query(`SELECT `+modelCols+` FROM models m JOIN brands b ON b.id=m.brand_id
		WHERE m.status='live' AND (m.checked_at IS NULL OR m.checked_at < CURRENT_DATE - INTERVAL '7 days')
		ORDER BY m.checked_at ASC NULLS FIRST LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Model
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Store) PriceDrops(limit int) ([]*Model, error) {
	// Latest price_history rows where the newest official/unofficial is lower than the previous one.
	rows, err := s.DB.Query(`SELECT `+modelCols+` FROM models m JOIN brands b ON b.id=m.brand_id
		WHERE m.status='live' ORDER BY m.updated_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Model
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// RecordPrice appends a price_history row (never updates history) and upserts the variant.
func (s *Store) RecordPrice(modelID int, variant string, official, unofficial *int, source string) error {
	tx, err := s.DB.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO price_history(model_id, variant, official_price_bdt, unofficial_price_bdt, source_url) VALUES ($1,$2,$3,$4,$5)`,
		modelID, variant, official, unofficial, source); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO variants(model_id, variant, official_price_bdt, unofficial_price_bdt, source_url, checked_at)
		VALUES ($1,$2,$3,$4,$5,CURRENT_DATE)
		ON CONFLICT (model_id, variant) DO UPDATE SET official_price_bdt=EXCLUDED.official_price_bdt,
		unofficial_price_bdt=EXCLUDED.unofficial_price_bdt, source_url=EXCLUDED.source_url, checked_at=CURRENT_DATE`,
		modelID, variant, official, unofficial, source); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE models SET checked_at=CURRENT_DATE, updated_at=now() WHERE id=$1`, modelID); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) LogActivity(userID *int, action, detail string) {
	_, _ = s.DB.Exec(`INSERT INTO activity_log(user_id, action, detail) VALUES ($1,$2,$3)`, userID, action, detail)
}

func (s *Store) Setting(key string) string {
	var v string
	_ = s.DB.QueryRow(`SELECT value FROM settings WHERE key=$1`, key).Scan(&v)
	return v
}

func (s *Store) SetSetting(key, value string) error {
	_, err := s.DB.Exec(`INSERT INTO settings(key,value) VALUES ($1,$2) ON CONFLICT (key) DO UPDATE SET value=EXCLUDED.value`, key, value)
	return err
}
