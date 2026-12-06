package handlers

import (
	"database/sql"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"phonepricebd/internal/store"
)

// StaticData drives the shared static.html template (about / contact /
// privacy / 404 / error pages).
type StaticData struct {
	Key   string // about | contact | privacy | notfound | error
	Title string
}

// HomeData is the data for home.html.
type HomeData struct {
	Counts     store.Counts
	Latest     []*store.Model
	Drops      []*store.Model
	Brands     []store.Brand
	Categories []store.Category
}

// ModelPageData is the data for model.html.
type ModelPageData struct {
	Model    *store.Model
	History  []store.PricePoint
	ChartSVG template.HTML
	Selected *store.Variant
	Images   []store.ProductImage // gallery images, display order (see gallery.go)
}

// VariantData is the data for the variant.html HTMX fragment.
type VariantData struct {
	Model   *store.Model
	Variant *store.Variant
}

// BudgetData is the data for budget.html (a curated list from lists/list_items).
type BudgetData struct {
	Title  string
	Kind   string
	Models []*store.Model
	Total  int
}

// CompareData is the data for compare.html.
// CompareSpecRow is one spec row of the compare table: the union of the
// selected models' SpecList labels, so the table works for any category
// (phones today, laptops/accessories later) without a template change.
type CompareSpecRow struct {
	Label  string
	Values []string
}

type CompareData struct {
	Models   []*store.Model
	SpecRows []CompareSpecRow
}

// GuideListData is the data for guides.html.
type GuideListData struct {
	Guides []store.Guide
}

// Home is GET / — latest phones, recent price drops, brands, site counts.
func (h *Handler) Home(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		h.notFound(w, r)
		return
	}
	counts, err := h.Store.Counts()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	latest, _, err := h.Store.ListModels("live", "", "", 0, 12, 0)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	drops, _ := h.Store.PriceDrops(8)
	brands, _ := h.Store.Brands()
	categories, _ := h.Store.ListCategories()
	h.Render(w, r, "home", h.page(r,
		"ByteFlyo Shop — Phone Prices in Bangladesh (BDT)",
		"Latest official and unofficial mobile phone prices in Bangladesh, verified from listed sources. Compare phones, track price history and find the best phone under your budget.",
		"/", HomeData{Counts: counts, Latest: latest, Drops: drops, Brands: brands, Categories: categories}))
}

// ModelPage is GET /phone/{slug} (phones) or /product/{slug} (every other
// category) — full product page with variants, official vs unofficial
// prices, price history and key specs. No pros/cons: the DB has none,
// and they are never invented.
func (h *Handler) ModelPage(w http.ResponseWriter, r *http.Request) {
	slug := modelSlug(r)
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			h.notFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	history, _ := h.Store.PriceHistory(m.ID, 30)
	imgs, _ := h.Store.ImagesForModel(m.ID) // gallery: a DB error means no photos, never a 500
	data := ModelPageData{Model: m, Images: imgs}
	data.Selected = selectedVariant(m)
	if data.Selected != nil {
		// History/chart are per selected variant only: mixing variants
		// (e.g. 8/128 vs 12/256 prices) would draw a fake price drop.
		var filtered []store.PricePoint
		for _, p := range history {
			if p.Variant == data.Selected.Variant {
				filtered = append(filtered, p)
			}
		}
		data.History = filtered
		data.ChartSVG = buildChart(filtered)
	} else {
		data.History = history
		data.ChartSVG = buildChart(history)
	}
	desc := m.Brand + " " + m.Name + " price in Bangladesh"
	if p := bestPrice(m); p != nil {
		desc += " — " + formatBDT(p) + "."
	} else if m.Status == "discontinued" {
		desc += " — discontinued, no live price."
	} else {
		desc += " — price on request (not verified yet)."
	}
	if m.Chipset != "" {
		desc += " " + m.Chipset + "."
	} else if specs := m.SpecList(); len(specs) > 0 {
		desc += " " + specs[0].Label + ": " + specs[0].Value + "."
	}
	p := h.page(r, m.Brand+" "+m.Name+" Price in Bangladesh — ByteFlyo Shop", desc, m.CanonicalPath(), data)
	p.JSONLD = template.JS(productJSONLD(r, h, m))
	h.Render(w, r, "model", p)
}

// modelSlug reads the {slug} path value for both product URL shapes:
// /phone/{slug} and /product/{slug} (plus their /variant fragments).
// The prefix is checked explicitly: pathSlug's TrimPrefix fallback would
// otherwise return a non-empty wrong value for the other prefix.
func modelSlug(r *http.Request) string {
	if v := r.PathValue("slug"); v != "" {
		return v
	}
	for _, prefix := range []string{"/phone/", "/product/"} {
		if strings.HasPrefix(r.URL.Path, prefix) {
			s := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
			// The /variant fragment shares this helper; strip its suffix.
			return strings.TrimSuffix(s, "/variant")
		}
	}
	return ""
}

// VariantFragment is GET /phone/{slug}/variant or /product/{slug}/variant
// (?v=...) — HTMX fragment with the selected variant's official/unofficial
// prices, source and check date.
func (h *Handler) VariantFragment(w http.ResponseWriter, r *http.Request) {
	slug := modelSlug(r)
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			h.notFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	want := strings.TrimSpace(r.URL.Query().Get("v"))
	var sel *store.Variant
	for i := range m.VariantList {
		if m.VariantList[i].Variant == want {
			sel = &m.VariantList[i]
			break
		}
	}
	if sel == nil {
		sel = selectedVariant(m)
	}
	if sel == nil {
		http.Error(w, "no variants for this model", http.StatusNotFound)
		return
	}
	h.RenderFragment(w, r, "variant", VariantData{Model: m, Variant: sel})
}

// selectedVariant prefers the first variant with any verified price,
// otherwise the first variant, otherwise nil.
func selectedVariant(m *store.Model) *store.Variant {
	if len(m.VariantList) == 0 {
		return nil
	}
	for i := range m.VariantList {
		if m.VariantList[i].Official != nil || m.VariantList[i].Unofficial != nil {
			return &m.VariantList[i]
		}
	}
	return &m.VariantList[0]
}

// bestPrice returns the model's lowest verified price (official first),
// or nil when nothing is verified.
func bestPrice(m *store.Model) *int {
	var best *int
	for _, v := range m.VariantList {
		for _, p := range []*int{v.Official, v.Unofficial} {
			if p != nil && (best == nil || *p < *best) {
				best = p
			}
		}
	}
	if best == nil {
		if m.Official != nil {
			return m.Official
		}
		return m.Unofficial
	}
	return best
}

// BrandIndex is GET /brands — every brand with live model counts.
func (h *Handler) BrandIndex(w http.ResponseWriter, r *http.Request) {
	brands, err := h.Store.Brands()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.Render(w, r, "brands", h.page(r,
		"All Mobile Brands in Bangladesh — ByteFlyo Shop",
		"Browse mobile phones by brand: Samsung, Xiaomi, Apple, Vivo, Oppo, Realme and more — with live prices in Bangladesh.",
		"/brands", brands))
}

// BrandPage is GET /brand/{slug} — all models of one brand, paginated.
func (h *Handler) BrandPage(w http.ResponseWriter, r *http.Request) {
	slug := pathSlug(r, "slug", "/brand/")
	brand, err := h.Store.BrandBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			h.notFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	const perPage = 24
	page := pageParam(r)
	models, total, err := h.Store.ListModels("", slug, "", 0, perPage, (page-1)*perPage)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.Render(w, r, "brand", h.page(r,
		brand.Name+" Price in Bangladesh — ByteFlyo Shop",
		"Latest "+brand.Name+" prices in Bangladesh with official and unofficial prices, specifications and price history.",
		"/brand/"+brand.Slug, struct {
			Brand  *store.Brand
			Models []*store.Model
			Total  int
			Page   int
			Pages  int
		}{Brand: brand, Models: models, Total: total, Page: page, Pages: (total + perPage - 1) / perPage}))
}

// CategoryPageData is the data for category.html.
type CategoryPageData struct {
	Category *store.Category
	Models   []*store.Model
	Total    int
	Page     int
	Pages    int
}

// CategoryPage is GET /category/{slug} — every product in one category,
// paginated. This is the generic category hub: phones, and later laptops,
// PC accessories and everything else, all render through this one handler
// and template. No per-category code exists anywhere.
func (h *Handler) CategoryPage(w http.ResponseWriter, r *http.Request) {
	slug := pathSlug(r, "slug", "/category/")
	cat, err := h.Store.CategoryBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			h.notFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	const perPage = 24
	page := pageParam(r)
	models, total, err := h.Store.ModelsByCategory(slug, perPage, (page-1)*perPage)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	name := cat.PluralName
	if name == "" {
		name = cat.Name
	}
	h.Render(w, r, "category", h.page(r,
		name+" Price in Bangladesh — ByteFlyo Shop",
		"Latest "+name+" prices in Bangladesh with official and unofficial prices, specifications and price history.",
		"/category/"+cat.Slug,
		CategoryPageData{Category: cat, Models: models, Total: total, Page: page, Pages: (total + perPage - 1) / perPage}))
}

// BudgetList is GET /budget/{slug} — a curated list read straight from the
// lists and list_items tables (e.g. under-20000, under-30000, under-15000,
// under-50000, best-camera, best-battery). A slug with no list is a 404.
func (h *Handler) BudgetList(w http.ResponseWriter, r *http.Request) {
	slug := pathSlug(r, "slug", "/budget/")
	var listID int
	var title, kind string
	var maxPrice sql.NullInt64
	err := h.Store.DB.QueryRow(
		`SELECT id, title, kind, max_price_bdt FROM lists WHERE slug=$1`, slug).
		Scan(&listID, &title, &kind, &maxPrice)
	if err != nil {
		if err == sql.ErrNoRows {
			h.notFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	rows, err := h.Store.DB.Query(
		`SELECT m.id, m.brand_id, b.name, b.slug, m.name, m.slug, m.launch_year, m.status,
			m.chipset, m.display, m.battery, m.main_camera, m.ram_storage_variants, m.source_url, m.checked_at,
			(SELECT v.official_price_bdt FROM variants v WHERE v.model_id=m.id ORDER BY v.id LIMIT 1),
			(SELECT v.unofficial_price_bdt FROM variants v WHERE v.model_id=m.id ORDER BY v.id LIMIT 1),
			c.slug, c.name, m.specs
		FROM list_items li
		JOIN models m ON m.id=li.model_id
		JOIN brands b ON b.id=m.brand_id
		JOIN categories c ON c.id=m.category_id
		WHERE li.list_id=$1 AND m.status='live'
		ORDER BY li.position, m.launch_year DESC, m.name`, listID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	defer rows.Close()
	// Manual scan (same column order as store.modelCols, plus the
	// category/specs tail — kept in sync by hand, see scanBudgetRows).
	models, err := scanBudgetRows(rows)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	desc := title + " — mobile phones in Bangladesh with verified prices."
	if maxPrice.Valid {
		desc = fmt.Sprintf("%s — best phones under %s in Bangladesh, with verified official and unofficial prices.", title, formatBDT(int(maxPrice.Int64)))
	}
	h.Render(w, r, "budget", h.page(r, title+" — ByteFlyo Shop", desc, "/budget/"+slug,
		BudgetData{Title: title, Kind: kind, Models: models, Total: len(models)}))
}

func scanBudgetRows(rows *sql.Rows) ([]*store.Model, error) {
	var out []*store.Model
	for rows.Next() {
		var m store.Model
		var off, unoff sql.NullInt64
		var specsRaw []byte
		if err := rows.Scan(&m.ID, &m.BrandID, &m.Brand, &m.BrandSlug, &m.Name, &m.Slug,
			&m.LaunchYear, &m.Status, &m.Chipset, &m.Display, &m.Battery, &m.MainCamera,
			&m.Variants, &m.SourceURL, &m.CheckedAt, &off, &unoff,
			&m.CategorySlug, &m.CategoryName, &specsRaw); err != nil {
			return nil, err
		}
		m.Specs = map[string]string{}
		if len(specsRaw) > 0 {
			_ = json.Unmarshal(specsRaw, &m.Specs)
		}
		if off.Valid {
			v := int(off.Int64)
			m.Official = &v
		}
		if unoff.Valid {
			v := int(unoff.Int64)
			m.Unofficial = &v
		}
		out = append(out, &m)
	}
	return out, rows.Err()
}

// Search is GET /search?q= — full page; HTMX requests to
// /search/fragment get only the results list.
func (h *Handler) Search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	data := struct {
		Query  string
		Models []*store.Model
		Total  int
	}{Query: q}
	if q != "" {
		models, total, err := h.Store.ListModels("live", "", q, 0, 24, 0)
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		data.Models = models
		data.Total = total
	}
	if r.Header.Get("HX-Request") == "true" || strings.HasSuffix(r.URL.Path, "/fragment") {
		h.RenderFragment(w, r, "search-results", data)
		return
	}
	h.Render(w, r, "search", h.page(r,
		"Search phones — ByteFlyo Shop",
		"Search mobile phones by name or brand and compare verified prices in Bangladesh.",
		"/search", data))
}

// Compare is GET /compare?a=&b=&c= — side-by-side specs for up to 3 models.
func (h *Handler) Compare(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	slugs := []string{q.Get("a"), q.Get("b"), q.Get("c")}
	var models []*store.Model
	seen := map[string]bool{}
	for _, s := range slugs {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] || len(models) >= 3 {
			continue
		}
		seen[s] = true
		m, err := h.Store.ModelBySlug(s)
		if err != nil {
			continue // unknown slug is skipped, never fatal
		}
		models = append(models, m)
	}
	// Spec rows: union of every selected model's SpecList labels, in
	// first-seen order; a model without a label shows "—".
	var labels []string
	seenLabel := map[string]bool{}
	for _, m := range models {
		for _, s := range m.SpecList() {
			if !seenLabel[s.Label] {
				seenLabel[s.Label] = true
				labels = append(labels, s.Label)
			}
		}
	}
	var specRows []CompareSpecRow
	for _, label := range labels {
		row := CompareSpecRow{Label: label}
		for _, m := range models {
			v := "—"
			for _, s := range m.SpecList() {
				if s.Label == label {
					v = s.Value
					break
				}
			}
			row.Values = append(row.Values, v)
		}
		specRows = append(specRows, row)
	}
	h.Render(w, r, "compare", h.page(r,
		"Compare Products — ByteFlyo Shop",
		"Compare up to three products side by side: prices and key specifications.",
		"/compare", CompareData{Models: models, SpecRows: specRows}))
}

// Upcoming is GET /upcoming — phones expected to launch, with launch alerts.
func (h *Handler) Upcoming(w http.ResponseWriter, r *http.Request) {
	items, err := h.Store.Upcoming()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.Render(w, r, "upcoming", h.page(r,
		"Upcoming Phones in Bangladesh — ByteFlyo Shop",
		"Upcoming mobile phones expected in Bangladesh, with expected launch dates and price ranges. Set a launch alert and we will watch for the launch.",
		"/upcoming", items))
}

// UpcomingAlert is POST /upcoming/alert — increments the alert count for
// one upcoming phone and returns the updated button fragment (HTMX).
func (h *Handler) UpcomingAlert(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	id, err := strconv.Atoi(r.FormValue("id"))
	if err != nil || id < 1 {
		http.Error(w, "invalid id", http.StatusBadRequest)
		return
	}
	var count int
	err = h.Store.DB.QueryRow(
		`UPDATE upcoming SET alert_count=alert_count+1 WHERE id=$1 RETURNING alert_count`, id).Scan(&count)
	if err != nil {
		if err == sql.ErrNoRows {
			http.Error(w, "upcoming phone not found", http.StatusNotFound)
			return
		}
		h.serverError(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("HX-Trigger", `{"toast":"Launch alert on — we will watch for this launch."}`)
	fmt.Fprintf(w, `<button class="btn btn-alert on" disabled>Alert on · %s watching</button>`, formatNum(count))
}

// GuideIndex is GET /guides — published buying guides.
func (h *Handler) GuideIndex(w http.ResponseWriter, r *http.Request) {
	guides, err := h.Store.Guides()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	var pub []store.Guide
	for _, g := range guides {
		if g.Status == "published" {
			pub = append(pub, g)
		}
	}
	h.Render(w, r, "guides", h.page(r,
		"Phone Buying Guides — ByteFlyo Shop",
		"Buying guides for mobile phones in Bangladesh: how to choose, what to check before you pay, and which phone fits your budget.",
		"/guides", GuideListData{Guides: pub}))
}

// GuidePage is GET /guide/{slug} — one published guide. Drafts are 404.
func (h *Handler) GuidePage(w http.ResponseWriter, r *http.Request) {
	slug := pathSlug(r, "slug", "/guide/")
	g, err := h.Store.GuideBySlug(slug)
	if err != nil || g.Status != "published" {
		if err != nil && err != sql.ErrNoRows {
			h.serverError(w, r, err)
			return
		}
		h.notFound(w, r)
		return
	}
	h.Render(w, r, "guide", h.page(r, g.Title+" — ByteFlyo Shop",
		g.Title+" — a ByteFlyo Shop buying guide.", "/guide/"+g.Slug, g))
}

// StaticPage serves /about, /contact and /privacy from one template.
func (h *Handler) StaticPage(w http.ResponseWriter, r *http.Request) {
	key := strings.Trim(r.URL.Path, "/")
	var title, desc string
	switch key {
	case "about":
		title, desc = "About ByteFlyo Shop", "How ByteFlyo Shop verifies mobile prices in Bangladesh — and what we never do."
	case "contact":
		title, desc = "Contact ByteFlyo Shop", "How to report a wrong price or a missing phone on ByteFlyo Shop."
	case "privacy":
		title, desc = "Privacy Policy — ByteFlyo Shop", "What ByteFlyo Shop collects (almost nothing) and how it is used."
	default:
		h.notFound(w, r)
		return
	}
	h.Render(w, r, "static", h.page(r, title+" — ByteFlyo Shop", desc, "/"+key,
		StaticData{Key: key, Title: title}))
}

// Sitemap is GET /sitemap.xml — live URLs from the database.
func (h *Handler) Sitemap(w http.ResponseWriter, r *http.Request) {
	type url struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod,omitempty"`
	}
	type urlset struct {
		XMLName xml.Name `xml:"urlset"`
		Xmlns   string   `xml:"xmlns,attr"`
		URLs    []url    `xml:"url"`
	}
	base := h.canonical(r, "/")
	base = strings.TrimSuffix(base, "/")
	add := func(p string) url { return url{Loc: base + p} }
	set := urlset{Xmlns: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	set.URLs = append(set.URLs, add("/"), add("/brands"), add("/upcoming"), add("/guides"),
		add("/about"), add("/contact"), add("/privacy"))
	if brands, err := h.Store.Brands(); err == nil {
		for _, b := range brands {
			set.URLs = append(set.URLs, add("/brand/"+b.Slug))
		}
	}
	if categories, err := h.Store.ListCategories(); err == nil {
		for _, c := range categories {
			set.URLs = append(set.URLs, add("/category/"+c.Slug))
		}
	}
	if models, _, err := h.Store.ListModels("live", "", "", 0, 5000, 0); err == nil {
		for _, m := range models {
			set.URLs = append(set.URLs, add(m.CanonicalPath()))
		}
	}
	if guides, err := h.Store.Guides(); err == nil {
		for _, g := range guides {
			if g.Status == "published" {
				set.URLs = append(set.URLs, add("/guide/"+g.Slug))
			}
		}
	}
	if rows, err := h.Store.DB.Query(`SELECT slug FROM lists ORDER BY position`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var slug string
			if err := rows.Scan(&slug); err == nil {
				set.URLs = append(set.URLs, add("/budget/"+slug))
			}
		}
	}
	w.Header().Set("Content-Type", "application/xml; charset=utf-8")
	_, _ = w.Write([]byte(xml.Header))
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	_ = enc.Encode(set)
}

// Health is GET /health — JSON status for monitoring.
func (h *Handler) Health(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{"status": "ok", "db": "ok", "models": 0}
	code := http.StatusOK
	if h.Store == nil || h.Store.DB == nil {
		out["status"], out["db"] = "degraded", "not configured"
		code = http.StatusServiceUnavailable
	} else if err := h.Store.DB.Ping(); err != nil {
		out["status"], out["db"] = "degraded", "error"
		code = http.StatusServiceUnavailable
	} else if c, err := h.Store.Counts(); err != nil {
		out["status"], out["db"] = "degraded", "error"
		code = http.StatusServiceUnavailable
	} else {
		out["models"] = c.TotalModels
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(out)
}

// buildChart renders an inline SVG line chart from price history
// (chronological, official price preferred, unofficial as fallback).
// Returns "" when there are fewer than two plottable points.
func buildChart(points []store.PricePoint) template.HTML {
	type pt struct {
		t time.Time
		v int
	}
	var data []pt
	for i := len(points) - 1; i >= 0; i-- {
		p := points[i]
		v := p.Official
		if v == nil {
			v = p.Unofficial
		}
		if v != nil {
			data = append(data, pt{p.RecordedAt, *v})
		}
	}
	if len(data) < 2 {
		return ""
	}
	sort.Slice(data, func(i, j int) bool { return data[i].t.Before(data[j].t) })
	min, max := data[0].v, data[0].v
	for _, d := range data {
		if d.v < min {
			min = d.v
		}
		if d.v > max {
			max = d.v
		}
	}
	if min == max {
		min -= 1000
		max += 1000
	}
	const (
		W, H = 640, 180
		padL = 46
		padR = 12
		padT = 14
		padB = 26
	)
	span := max - min
	x := func(i int) float64 {
		if len(data) == 1 {
			return padL
		}
		return padL + float64(W-padL-padR)*float64(i)/float64(len(data)-1)
	}
	y := func(v int) float64 {
		return padT + float64(H-padT-padB)*(1-float64(v-min)/float64(span))
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<svg viewBox="0 0 %d %d" class="chart" role="img" aria-label="Price history chart">`, W, H)
	// Gridlines + labels.
	for i := 0; i <= 4; i++ {
		v := min + span*i/4
		gy := y(v)
		fmt.Fprintf(&b, `<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" class="grid"/><text x="%d" y="%.1f" class="axis">%s</text>`,
			padL, gy, W-padR, gy, padL-6, gy+4, formatNum(v))
	}
	var pts strings.Builder
	for i, d := range data {
		fmt.Fprintf(&pts, "%.1f,%.1f ", x(i), y(d.v))
	}
	fmt.Fprintf(&b, `<polyline points="%s" class="line"/>`, strings.TrimSpace(pts.String()))
	for i, d := range data {
		fmt.Fprintf(&b, `<circle cx="%.1f" cy="%.1f" r="3.5" class="dot"><title>%s — %s</title></circle>`,
			x(i), y(d.v), d.t.Format("02 Jan 2006"), formatBDT(d.v))
	}
	fmt.Fprintf(&b, `<text x="%d" y="%d" class="axis">%s</text><text x="%d" y="%d" class="axis end">%s</text>`,
		padL, H-6, data[0].t.Format("02 Jan 2006"), W-padR, H-6, data[len(data)-1].t.Format("02 Jan 2006"))
	b.WriteString(`</svg>`)
	return template.HTML(b.String())
}

// productJSONLD builds the Product/Offer JSON-LD for a model page.
// An Offer is included only when a verified price exists.
func productJSONLD(r *http.Request, h *Handler, m *store.Model) string {
	price := bestPrice(m)
	prod := map[string]any{
		"@context": "https://schema.org",
		"@type":    "Product",
		"name":     m.Brand + " " + m.Name,
		"brand":    map[string]any{"@type": "Brand", "name": m.Brand},
		"url":      h.canonical(r, m.CanonicalPath()),
	}
	if specs := m.SpecList(); len(specs) > 0 {
		desc := []string{}
		for _, s := range specs {
			desc = append(desc, s.Label+": "+s.Value)
		}
		prod["description"] = strings.Join(desc, " · ")
	}
	if price != nil {
		avail := "https://schema.org/OutOfStock"
		if m.Status == "live" {
			avail = "https://schema.org/InStock"
		}
		prod["offers"] = map[string]any{
			"@type":         "Offer",
			"priceCurrency": "BDT",
			"price":         *price,
			"availability":  avail,
			"url":           h.canonical(r, m.CanonicalPath()),
		}
	}
	b, _ := json.Marshal(prod)
	return string(b)
}
