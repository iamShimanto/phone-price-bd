// Admin template rendering.
//
// Admin pages live in web/templates/admin/ and share admin/layout.html,
// which defines "admin_layout". Each page defines a "content" block.
// The funcMap reuses the public render.go helpers (formatBDT, formatNum,
// formatDate) — same package, no edits to render.go.
//
// AdminRender wraps the Page in adminPage so templates can also read .CSRF
// (the per-session CSRF token, rendered into every form as a hidden field).
package handlers

import (
	"fmt"
	"html/template"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"phonepricebd/internal/store"
)

// adminFuncMap is the template function map for admin pages.
var adminFuncMap = template.FuncMap{
	"formatBDT":  formatBDT,
	"formatNum":  formatNum,
	"formatDate": formatDate,
	"slug":       store.Slugify,
	"add":        func(a, b int) int { return a + b },
	"sub":        func(a, b int) int { return a - b },
	"lower":      strings.ToLower,
}

// adminPages are the admin page templates (layout + content).
var adminPages = []string{
	"login", "dashboard", "models", "model_edit", "prices", "price_detail",
	"brands", "lists", "upcoming", "guides", "guide_edit", "users", "settings", "activity",
	"media", "media_model", "media_preview",
}

var adminTmpl struct {
	once      sync.Once
	templates map[string]*template.Template
	loadErr   error
}

// adminPage is what admin templates receive: the public Page plus the
// per-session CSRF token. Page fields (Title, User, Data, ...) promote
// through the embedded *Page.
type adminPage struct {
	*Page
	CSRF string
}

func (h *Handler) loadAdmin() error {
	adminTmpl.once.Do(func() {
		dir := h.dir()
		base, err := template.New("admin_layout").Funcs(adminFuncMap).
			ParseFiles(filepath.Join(dir, "admin", "layout.html"))
		if err != nil {
			adminTmpl.loadErr = fmt.Errorf("parse admin layout: %w", err)
			return
		}
		adminTmpl.templates = make(map[string]*template.Template, len(adminPages))
		for _, name := range adminPages {
			t, err := base.Clone()
			if err != nil {
				adminTmpl.loadErr = fmt.Errorf("clone admin layout for %s: %w", name, err)
				return
			}
			if _, err := t.ParseFiles(filepath.Join(dir, "admin", name+".html")); err != nil {
				adminTmpl.loadErr = fmt.Errorf("parse admin %s: %w", name, err)
				return
			}
			adminTmpl.templates[name] = t
		}
	})
	return adminTmpl.loadErr
}

// AdminRender renders an admin page inside admin_layout.
func (h *Handler) AdminRender(w http.ResponseWriter, r *http.Request, page string, p *Page) {
	if err := h.loadAdmin(); err != nil {
		h.serverError(w, r, err)
		return
	}
	t, ok := adminTmpl.templates[page]
	if !ok {
		h.serverError(w, r, fmt.Errorf("unknown admin page template %q", page))
		return
	}
	if p == nil {
		p = &Page{}
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	data := &adminPage{Page: p, CSRF: csrfToken(w, r)}
	if err := t.ExecuteTemplate(w, "admin_layout", data); err != nil {
		http.Error(w, "template error: "+err.Error(), http.StatusInternalServerError)
	}
}
