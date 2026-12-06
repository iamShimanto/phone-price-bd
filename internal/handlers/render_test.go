package handlers

import (
	"database/sql"
	"net/http/httptest"
	"strings"
	"testing"

	"phonepricebd/internal/store"
)

// TestTemplatesParseAndRender renders every page with representative data
// (no database) so a template typo or missing field fails here, not in prod.
func TestTemplatesParseAndRender(t *testing.T) {
	h := &Handler{TemplateDir: "../../web/templates"}
	if err := h.load(); err != nil {
		t.Fatalf("template load: %v", err)
	}

	off, unoff := 54999, 49999
	m := &store.Model{
		ID: 1, Brand: "Samsung", BrandSlug: "samsung", Name: "Galaxy A56 5G",
		Slug: "samsung-galaxy-a56-5g", LaunchYear: 2025, Status: "live",
		Chipset: "Exynos 1580", Display: "6.7-inch AMOLED", Battery: "5000 mAh",
		MainCamera: "50 MP", Variants: "8GB/128GB, 8GB/256GB",
		SourceURL: "https://example.com/a56", Official: &off, Unofficial: &unoff,
		CheckedAt: sql.NullTime{},
	}
	m.VariantList = []store.Variant{
		{Variant: "8GB/128GB", Official: &off, Unofficial: &unoff},
		{Variant: "8GB/256GB", Official: &off},
	}
	brand := &store.Brand{ID: 1, Name: "Samsung", Slug: "samsung", Active: true, Count: 10, Live: 9}

	pages := map[string]*Page{
		"home":  {Title: "t", Data: HomeData{Counts: store.Counts{LiveModels: 9, Brands: 1}, Latest: []*store.Model{m}, Drops: []*store.Model{m}, Brands: []store.Brand{*brand}}},
		"model": {Title: "t", Data: ModelPageData{Model: m, Selected: &m.VariantList[0], ChartSVG: ""}},
		"brand": {Title: "t", Data: struct {
			Brand  *store.Brand
			Models []*store.Model
			Total  int
			Page   int
			Pages  int
		}{Brand: brand, Models: []*store.Model{m}, Total: 1, Page: 1, Pages: 1}},
		"brands": {Title: "t", Data: []store.Brand{*brand}},
		"budget": {Title: "t", Data: BudgetData{Title: "Under ৳20,000", Kind: "budget", Models: []*store.Model{m}, Total: 1}},
		"search": {Title: "t", Data: struct {
			Query  string
			Models []*store.Model
			Total  int
		}{Query: "galaxy", Models: []*store.Model{m}, Total: 1}},
		"compare":  {Title: "t", Data: CompareData{Models: []*store.Model{m}}},
		"upcoming": {Title: "t", Data: []map[string]any{{"ID": 1, "Name": "Galaxy S27", "Brand": "Samsung", "Expected": "Feb 2027", "PriceRange": "৳90,000–110,000", "Alerts": 12, "Status": "expected"}}},
		"guide":    {Title: "t", Data: &store.Guide{Slug: "g", Title: "Guide", Body: "First para.\n\nSecond para.", Status: "published", Views: 3}},
		"guides":   {Title: "t", Data: GuideListData{Guides: []store.Guide{{Slug: "g", Title: "Guide", Status: "published", Views: 3}}}},
		"static":   {Title: "t", Data: StaticData{Key: "about", Title: "About"}},
	}
	for name, p := range pages {
		req := httptest.NewRequest("GET", "/", nil)
		rec := httptest.NewRecorder()
		h.Render(rec, req, name, p)
		if rec.Code != 200 {
			t.Errorf("page %s: status %d", name, rec.Code)
		}
		if rec.Body.Len() == 0 {
			t.Errorf("page %s: empty body", name)
		}
	}

	// Static variants.
	for _, key := range []string{"contact", "privacy", "notfound", "error"} {
		req := httptest.NewRequest("GET", "/", nil)
		rec := httptest.NewRecorder()
		h.Render(rec, req, "static", &Page{Title: "t", Data: StaticData{Key: key, Title: key}})
		if rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("static %s: status %d len %d", key, rec.Code, rec.Body.Len())
		}
	}

	// HTMX: content block only, no layout.
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	h.Render(rec, req, "home", pages["home"])
	if strings.Contains(rec.Body.String(), "<html") {
		t.Errorf("HTMX render should not include the layout")
	}

	// Fragments.
	frags := map[string]any{
		"variant": VariantData{Model: m, Variant: &m.VariantList[0]},
		"search-results": struct {
			Query  string
			Models []*store.Model
			Total  int
		}{Query: "galaxy", Models: []*store.Model{m}, Total: 1},
	}
	for name, data := range frags {
		req := httptest.NewRequest("GET", "/", nil)
		rec := httptest.NewRecorder()
		h.RenderFragment(rec, req, name, data)
		if rec.Code != 200 || rec.Body.Len() == 0 {
			t.Errorf("fragment %s: status %d len %d", name, rec.Code, rec.Body.Len())
		}
	}

	// formatBDT / formatDate sanity.
	if got := formatBDT(&off); got != "৳54,999" {
		t.Errorf("formatBDT = %q", got)
	}
	if got := formatBDT(nil); got != "—" {
		t.Errorf("formatBDT(nil) = %q", got)
	}
	if got := formatBDT(1000); got != "৳1,000" {
		t.Errorf("formatBDT(1000) = %q", got)
	}
}
