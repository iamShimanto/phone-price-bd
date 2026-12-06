package store_test

import (
	"testing"

	"phonepricebd/internal/store"
)

func TestSlugify(t *testing.T) {
	cases := map[string]string{
		"Galaxy A56 5G":       "galaxy-a56-5g",
		"iPhone 14 Pro Max":   "iphone-14-pro-max",
		"Redmi Note 14 (5G)":  "redmi-note-14-5g",
		"  Walton Primo  ":    "walton-primo",
		"Nothing Phone (3a)":  "nothing-phone-3a",
		"POCO X7 Pro":         "poco-x7-pro",
		"Samsung":             "samsung",
		"Galaxy S25 Ultra 5G": "galaxy-s25-ultra-5g",
	}
	for in, want := range cases {
		if got := store.Slugify(in); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestModelSlug(t *testing.T) {
	if got := store.ModelSlug("Samsung", "Galaxy A56 5G"); got != "samsung-galaxy-a56-5g" {
		t.Errorf("ModelSlug = %q", got)
	}
}

func TestModelCanonicalPath(t *testing.T) {
	phone := &store.Model{Slug: "galaxy-a56-5g", CategorySlug: "phones"}
	if got := phone.CanonicalPath(); got != "/phone/galaxy-a56-5g" {
		t.Errorf("phone CanonicalPath = %q", got)
	}
	laptop := &store.Model{Slug: "thinkpad-t14", CategorySlug: "laptops"}
	if got := laptop.CanonicalPath(); got != "/product/thinkpad-t14" {
		t.Errorf("laptop CanonicalPath = %q", got)
	}
	// Empty category (e.g. rows read by a query that predates categories)
	// still resolves to the v1 phone URL.
	legacy := &store.Model{Slug: "galaxy-a56-5g"}
	if got := legacy.CanonicalPath(); got != "/phone/galaxy-a56-5g" {
		t.Errorf("legacy CanonicalPath = %q", got)
	}
}

func TestModelSpecList(t *testing.T) {
	// Phones with empty generic specs fall back to the phone columns.
	phone := &store.Model{Slug: "a56", CategorySlug: "phones",
		Chipset: "Exynos 1580", Display: "6.7-inch AMOLED", Battery: "5000 mAh",
		MainCamera: "50 MP", LaunchYear: 2025}
	specs := phone.SpecList()
	if len(specs) != 5 || specs[0].Label != "Chipset" || specs[0].Value != "Exynos 1580" {
		t.Errorf("phone SpecList = %v", specs)
	}
	if got := phone.TopSpecs(2); len(got) != 2 {
		t.Errorf("TopSpecs(2) = %v", got)
	}
	// Generic specs win when present (e.g. a laptop).
	laptop := &store.Model{Slug: "t14", CategorySlug: "laptops", Chipset: "should be ignored",
		Specs: map[string]string{"Storage": "512GB SSD", "CPU": "Intel Core i5", "RAM": "16GB"}}
	specs = laptop.SpecList()
	if len(specs) != 3 || specs[0].Label != "CPU" || specs[1].Label != "RAM" || specs[2].Label != "Storage" {
		t.Errorf("laptop SpecList = %v (want sorted CPU, RAM, Storage)", specs)
	}
	if got := laptop.SpecsText(); got != "CPU: Intel Core i5\nRAM: 16GB\nStorage: 512GB SSD" {
		t.Errorf("SpecsText = %q", got)
	}
}
