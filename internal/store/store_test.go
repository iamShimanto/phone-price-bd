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
