// Package handlers serves the public ByteFlyo Shop site.
//
// Templates live in web/templates and are loaded from disk at startup
// (TemplateDir, default "web/templates" relative to the process working
// directory, i.e. the repo root when running cmd/server). Each page
// template defines a "content" block; layout.html defines "layout".
// HTMX requests (HX-Request header) get only the "content" block.
package handlers

import (
	"bytes"
	"database/sql"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"phonepricebd/internal/auth"
	"phonepricebd/internal/store"
)

// Handler holds the shared dependencies for the public handlers.
type Handler struct {
	Store       *store.Store
	TemplateDir string // default "web/templates"

	once      sync.Once
	templates map[string]*template.Template // page name -> layout + page
	frags     map[string]*template.Template // fragment name -> fragment file only
	loadErr   error
}

// Page is the data every page template receives.
type Page struct {
	Title       string
	Description string
	Canonical   string
	JSONLD      template.JS
	User        *auth.User
	Data        any
}

// pageNames are the full-page templates (layout + content).
var pageNames = []string{
	"home", "model", "brand", "brands", "budget", "search",
	"compare", "upcoming", "guide", "guides", "static", "category",
}

// fragFiles maps a fragment template name to its file.
var fragFiles = map[string]string{
	"variant":        "variant.html",
	"search-results": "search.html",
}

// funcMap is shared by every template.
var funcMap = template.FuncMap{
	"formatBDT":   formatBDT,
	"formatNum":   formatNum,
	"formatDate":  formatDate,
	"formatBody":  formatBody,
	"slug":        store.Slugify,
	"add":         func(a, b int) int { return a + b },
	"sub":         func(a, b int) int { return a - b },
	"lower":       strings.ToLower,
	"title":       titleCase,
	"variantView": func(m *store.Model, v *store.Variant) VariantData { return VariantData{Model: m, Variant: v} },
}

// extraFiles are parsed into a page's template set in addition to its own file.
var extraFiles = map[string][]string{
	"model": {"variant.html"},
}

// formatBDT renders a price as "৳54,999", or "—" when there is no price.
// Accepts *int, int, int64 and sql.NullInt64; anything else is "—".
func formatBDT(v any) string {
	n, ok := intValue(v)
	if !ok {
		return "—"
	}
	return "৳" + formatNum(n)
}

// formatNum renders an integer with thousands separators: 54999 -> "54,999".
func formatNum(v any) string {
	n, ok := intValue(v)
	if !ok {
		return "—"
	}
	if n < 0 {
		return "-" + groupDigits(-n)
	}
	return groupDigits(n)
}

func intValue(v any) (int, bool) {
	switch t := v.(type) {
	case nil:
		return 0, false
	case *int:
		if t == nil {
			return 0, false
		}
		return *t, true
	case int:
		return t, true
	case int64:
		return int(t), true
	case sql.NullInt64:
		if !t.Valid {
			return 0, false
		}
		return int(t.Int64), true
	default:
		return 0, false
	}
}

func groupDigits(n int) string {
	s := strconv.Itoa(n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
	}
	for i := rem; i < len(s); i += 3 {
		if b.Len() > 0 {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

// formatDate renders a date as "12 Jan 2026", or "—" when unknown.
// Accepts sql.NullTime, time.Time and "2006-01-02" strings.
func formatDate(v any) string {
	switch t := v.(type) {
	case nil:
		return "—"
	case sql.NullTime:
		if !t.Valid {
			return "—"
		}
		return t.Time.Format("02 Jan 2006")
	case time.Time:
		if t.IsZero() {
			return "—"
		}
		return t.Format("02 Jan 2006")
	case string:
		if t == "" {
			return "—"
		}
		if d, err := time.Parse("2006-01-02", t); err == nil {
			return d.Format("02 Jan 2006")
		}
		return t
	default:
		return "—"
	}
}

// formatBody renders stored guide body text as safe HTML: paragraphs are
// escaped, blank lines split paragraphs, single newlines become <br>.
func formatBody(body string) template.HTML {
	var b strings.Builder
	for _, para := range strings.Split(strings.TrimSpace(body), "\n\n") {
		para = strings.TrimSpace(para)
		if para == "" {
			continue
		}
		b.WriteString("<p>")
		b.WriteString(template.HTMLEscapeString(para))
		b.WriteString("</p>")
	}
	// Single newlines inside a paragraph were escaped as-is; turn them into <br>.
	return template.HTML(strings.ReplaceAll(b.String(), "\n", "<br>"))
}

func titleCase(s string) string {
	words := strings.Fields(s)
	for i, w := range words {
		if len(w) > 0 {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

func (h *Handler) dir() string {
	if h.TemplateDir != "" {
		return h.TemplateDir
	}
	return "web/templates"
}

// load parses the layout once and builds one template set per page.
func (h *Handler) load() error {
	h.once.Do(func() {
		dir := h.dir()
		base, err := template.New("layout").Funcs(funcMap).ParseFiles(filepath.Join(dir, "layout.html"))
		if err != nil {
			h.loadErr = fmt.Errorf("parse layout: %w", err)
			return
		}
		h.templates = make(map[string]*template.Template, len(pageNames))
		for _, name := range pageNames {
			t, err := base.Clone()
			if err != nil {
				h.loadErr = fmt.Errorf("clone layout for %s: %w", name, err)
				return
			}
			files := []string{filepath.Join(dir, name+".html")}
			for _, extra := range extraFiles[name] {
				files = append(files, filepath.Join(dir, extra))
			}
			if _, err := t.ParseFiles(files...); err != nil {
				h.loadErr = fmt.Errorf("parse %s: %w", name, err)
				return
			}
			h.templates[name] = t
		}
		h.frags = make(map[string]*template.Template, len(fragFiles))
		for frag, file := range fragFiles {
			// Fragments also get layout.html so shared partials
			// (e.g. "model-card") are available.
			t, err := template.New("").Funcs(funcMap).ParseFiles(
				filepath.Join(dir, "layout.html"), filepath.Join(dir, file))
			if err != nil {
				h.loadErr = fmt.Errorf("parse fragment %s: %w", frag, err)
				return
			}
			h.frags[frag] = t
		}
	})
	return h.loadErr
}

// Render renders a full page, or only its "content" block for HTMX requests.
func (h *Handler) Render(w http.ResponseWriter, r *http.Request, page string, p *Page) {
	if err := h.load(); err != nil {
		h.serverError(w, r, err)
		return
	}
	t, ok := h.templates[page]
	if !ok {
		h.serverError(w, r, fmt.Errorf("unknown page template %q", page))
		return
	}
	if p == nil {
		p = &Page{}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	name := "layout"
	if r.Header.Get("HX-Request") == "true" {
		name = "content"
	}
	// Execute into a buffer first: a template error must be a clean 500,
	// never a truncated 200 page with the error text in the middle.
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, name, p); err != nil {
		slog.Error("template render failed", "page", page, "err", err)
		h.serverError(w, r, err)
		return
	}
	_, _ = buf.WriteTo(w)
}

// RenderFragment renders a named template from a fragment file
// (no layout). Used for HTMX partials.
func (h *Handler) RenderFragment(w http.ResponseWriter, r *http.Request, frag string, data any) {
	if err := h.load(); err != nil {
		h.serverError(w, r, err)
		return
	}
	t, ok := h.frags[frag]
	if !ok {
		h.serverError(w, r, fmt.Errorf("unknown fragment %q", frag))
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, frag, data); err != nil {
		slog.Error("template fragment render failed", "frag", frag, "err", err)
		h.serverError(w, r, err)
		return
	}
	_, _ = buf.WriteTo(w)
}

// page builds a Page with the logged-in admin (if any) and a canonical URL
// derived from the request host, so no domain is hard-coded.
func (h *Handler) page(r *http.Request, title, desc, path string, data any) *Page {
	p := &Page{Title: title, Description: desc, Canonical: h.canonical(r, path), Data: data}
	if h.Store != nil && h.Store.DB != nil {
		p.User = auth.CurrentUser(h.Store.DB, r)
	}
	return p
}

func (h *Handler) canonical(r *http.Request, path string) string {
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	if host == "" {
		host = "byteflyo.shop"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return scheme + "://" + host + path
}

// pathSlug reads a path parameter (Go 1.22+ ServeMux) with a prefix-trim
// fallback, so the handler works under either routing style.
func pathSlug(r *http.Request, name, prefix string) string {
	if v := r.PathValue(name); v != "" {
		return v
	}
	return strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
}

// pageParam parses ?page=N (1-based), defaulting to 1.
func pageParam(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || n < 1 {
		return 1
	}
	return n
}

// notFound renders the static 404 page.
func (h *Handler) notFound(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusNotFound)
	h.Render(w, r, "static", h.page(r, "Page not found — ByteFlyo Shop",
		"The page you asked for does not exist.", r.URL.Path,
		StaticData{Key: "notfound", Title: "Page not found"}))
}

// serverError renders a plain 500 (never leaks internals to visitors).
func (h *Handler) serverError(w http.ResponseWriter, r *http.Request, err error) {
	// Keep the error server-side only; visitors get a generic page.
	// Log it: a silent 500 is undebuggable in production.
	slog.Error("server error", "path", r.URL.Path, "err", err)
	w.WriteHeader(http.StatusInternalServerError)
	// Best effort: render the static page; fall back to plain text.
	if loadErr := h.load(); loadErr == nil {
		if t, ok := h.templates["static"]; ok {
			_ = t.ExecuteTemplate(w, "layout", h.page(r, "Something went wrong — ByteFlyo Shop",
				"An unexpected error occurred. Please try again.", r.URL.Path,
				StaticData{Key: "error", Title: "Something went wrong"}))
			return
		}
	}
	http.Error(w, "Something went wrong. Please try again.", http.StatusInternalServerError)
}
