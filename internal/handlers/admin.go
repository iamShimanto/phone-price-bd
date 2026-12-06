// Admin handlers for ByteFlyo Shop.
//
// Roles: writer = guides only, editor = prices + models,
// super_admin = everything including users and settings.
// All writes are logged via store.LogActivity and redirect with ?toast=
// (rendered as a toast by the admin layout JS, never an inline banner).
// Price history is append-only: new prices go through store.RecordPrice;
// price_history rows are never updated or deleted.
package handlers

import (
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"phonepricebd/internal/auth"
	"phonepricebd/internal/store"
)

// Admin roles (see users.role CHECK constraint in migrations/001_schema.sql).
const (
	roleSuperAdmin = "super_admin"
	roleEditor     = "editor"
	roleWriter     = "writer"
)

// AdminRoutes registers every admin route on mux. Called from cmd/server/main.go.
func AdminRoutes(mux *http.ServeMux, h *Handler) {
	mux.HandleFunc("/admin/login", h.Login)
	mux.HandleFunc("POST /admin/logout", h.RequireAdmin(nil, h.Logout))
	mux.HandleFunc("/admin", h.RequireAdmin(nil, h.Dashboard))
	mux.HandleFunc("/admin/models", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Models))
	mux.HandleFunc("/admin/models/{slug}/edit", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.ModelEdit))
	mux.HandleFunc("/admin/prices", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Prices))
	mux.HandleFunc("POST /admin/prices/record", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.PriceRecord))
	mux.HandleFunc("/admin/prices/{slug}", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.PriceDetail))
	mux.HandleFunc("/admin/brands", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Brands))
	mux.HandleFunc("/admin/lists", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Lists))
	// /admin/featured is the sidebar link for the lists section.
	mux.HandleFunc("/admin/featured", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Lists))
	mux.HandleFunc("/admin/upcoming", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.UpcomingAdmin))
	mux.HandleFunc("/admin/guides", h.RequireAdmin([]string{roleSuperAdmin, roleEditor, roleWriter}, h.GuidesAdmin))
	mux.HandleFunc("/admin/guides/{slug}/edit", h.RequireAdmin([]string{roleSuperAdmin, roleEditor, roleWriter}, h.GuideEdit))
	mux.HandleFunc("/admin/users", h.RequireAdmin([]string{roleSuperAdmin}, h.UsersAdmin))
	mux.HandleFunc("/admin/settings", h.RequireAdmin([]string{roleSuperAdmin}, h.SettingsAdmin))
	mux.HandleFunc("/admin/activity", h.RequireAdmin(nil, h.ActivityAdmin))
	// Media: model photos (editor + super_admin; writer excluded).
	// POST /admin/media is the per-model image actions (set primary,
	// reorder, delete); the upload itself is POST .../upload.
	mux.HandleFunc("GET /admin/media", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Media))
	mux.HandleFunc("POST /admin/media", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.Media))
	mux.HandleFunc("GET /admin/media/{slug}", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.MediaModel))
	mux.HandleFunc("POST /admin/media/{slug}/upload", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.MediaUpload))
	// Serves one processed variant of an unconfirmed upload for the
	// before/after preview page (signed token, 15 min expiry).
	mux.HandleFunc("GET /admin/media/preview/{token}/{size}", h.RequireAdmin([]string{roleSuperAdmin, roleEditor}, h.MediaPreviewFile))
}

// RequireAdmin is middleware: it redirects anonymous visitors to the login
// page and rejects logged-in users whose role is not in allowed.
// An empty allowed list means "any logged-in admin".
func (h *Handler) RequireAdmin(allowed []string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		u := h.adminUser(r)
		if u == nil {
			http.Redirect(w, r, "/admin/login", http.StatusSeeOther)
			return
		}
		for _, role := range allowed {
			if u.Role == role {
				next(w, r)
				return
			}
		}
		if len(allowed) > 0 {
			http.Error(w, "Forbidden: your role ("+u.Role+") cannot access this section.", http.StatusForbidden)
			return
		}
		next(w, r)
	}
}

// adminUser returns the logged-in admin for the request, or nil.
func (h *Handler) adminUser(r *http.Request) *auth.User {
	if h.Store == nil || h.Store.DB == nil {
		return nil
	}
	return auth.CurrentUser(h.Store.DB, r)
}

// --- CSRF -------------------------------------------------------------------

const csrfCookie = "ppbd_csrf"

// csrfToken returns the per-session CSRF token, creating and setting the
// cookie when there is none yet. The token is rendered into forms by
// AdminRender (see admin_render.go) as a hidden field.
func csrfToken(w http.ResponseWriter, r *http.Request) string {
	if c, err := r.Cookie(csrfCookie); err == nil && len(c.Value) == 64 {
		return c.Value
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	tok := hex.EncodeToString(b)
	http.SetCookie(w, &http.Cookie{
		Name:     csrfCookie,
		Value:    tok,
		Path:     "/admin",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   86400,
	})
	return tok
}

// checkCSRF compares the hidden form field against the csrf cookie.
// On mismatch it writes a 403 and returns false.
func checkCSRF(w http.ResponseWriter, r *http.Request) bool {
	// ParseForm does not reliably surface multipart fields into r.Form,
	// so parse multipart bodies explicitly first (the upload handler does
	// the same before calling this). Without this, a multipart POST with
	// a correct token fails with 403 — verified live 2026-12-06.
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			http.Error(w, "Could not read the form. Please try again.", http.StatusBadRequest)
			return false
		}
	} else if err := r.ParseForm(); err != nil {
		http.Error(w, "Could not read the form. Please try again.", http.StatusBadRequest)
		return false
	}
	c, err := r.Cookie(csrfCookie)
	form := r.FormValue("csrf_token")
	if err != nil || form == "" || subtle.ConstantTimeCompare([]byte(c.Value), []byte(form)) != 1 {
		http.Error(w, "Invalid CSRF token. Please reload the page and try again.", http.StatusForbidden)
		return false
	}
	return true
}

// --- helpers ----------------------------------------------------------------

func redirectToast(w http.ResponseWriter, r *http.Request, path, msg string) {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	http.Redirect(w, r, path+sep+"toast="+url.QueryEscape(msg), http.StatusSeeOther)
}

func clientIP(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return strings.TrimSpace(strings.Split(xff, ",")[0])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// parsePrice parses an optional price field: "" means "no price" (NULL,
// never invented), otherwise it must be a positive whole number of taka.
func parsePrice(s string) (*int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("price must be a positive whole number of taka")
	}
	return &n, nil
}

func (h *Handler) logActivity(r *http.Request, action, detail string) {
	if u := h.adminUser(r); u != nil {
		uid := u.ID
		h.Store.LogActivity(&uid, action, detail)
	}
}

func methodNotAllowed(w http.ResponseWriter) {
	http.Error(w, "Method not allowed.", http.StatusMethodNotAllowed)
}

// --- login / logout ---------------------------------------------------------

// LoginData drives login.html.
type LoginData struct {
	Error    string
	Username string
}

// Login is GET/POST /admin/login. Failed logins are locked out by the auth
// package (5 failures = 15 minute lock).
func (h *Handler) Login(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.AdminRender(w, r, "login", h.page(r, "Admin sign in — ByteFlyo Shop",
			"Sign in to the ByteFlyo Shop admin.", "/admin/login", LoginData{}))
	case http.MethodPost:
		if !checkCSRF(w, r) {
			return
		}
		username := strings.TrimSpace(r.FormValue("username"))
		password := r.FormValue("password")
		fail := func(msg string) {
			h.AdminRender(w, r, "login", h.page(r, "Admin sign in — ByteFlyo Shop",
				"Sign in to the ByteFlyo Shop admin.", "/admin/login",
				LoginData{Error: msg, Username: username}))
		}
		if username == "" || password == "" {
			fail("Username and password are required.")
			return
		}
		u, tok, err := auth.Login(h.Store.DB, username, password, r.UserAgent(), clientIP(r))
		if err != nil {
			fail(err.Error())
			return
		}
		auth.SetSessionCookie(w, tok)
		uid := u.ID
		h.Store.LogActivity(&uid, "login", u.Username+" signed in")
		redirectToast(w, r, "/admin", "Welcome back, "+u.Username)
	default:
		methodNotAllowed(w)
	}
}

// Logout is POST /admin/logout.
func (h *Handler) Logout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !checkCSRF(w, r) {
		return
	}
	h.logActivity(r, "logout", "signed out")
	auth.ClearSession(w, h.Store.DB, r)
	redirectToast(w, r, "/admin/login", "Signed out")
}

// --- dashboard --------------------------------------------------------------

// ActivityRow is one row of the activity log.
type ActivityRow struct {
	Action    string
	Detail    string
	Username  string
	CreatedAt time.Time
}

// DashboardData drives dashboard.html.
type DashboardData struct {
	Counts   store.Counts
	Stale    []*store.Model
	Activity []ActivityRow
}

func (h *Handler) recentActivity(limit int) ([]ActivityRow, error) {
	rows, err := h.Store.DB.Query(`SELECT a.action, a.detail, COALESCE(u.username, ''), a.created_at
		FROM activity_log a LEFT JOIN users u ON u.id = a.user_id
		ORDER BY a.created_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActivityRow
	for rows.Next() {
		var a ActivityRow
		if err := rows.Scan(&a.Action, &a.Detail, &a.Username, &a.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// Dashboard is GET /admin — counts, the 7-day stale queue, recent activity.
func (h *Handler) Dashboard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	counts, err := h.Store.Counts()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	stale, _ := h.Store.StaleModels(10)
	activity, err := h.recentActivity(20)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.AdminRender(w, r, "dashboard", h.page(r, "Admin dashboard — ByteFlyo Shop",
		"ByteFlyo Shop admin overview.", "/admin",
		DashboardData{Counts: counts, Stale: stale, Activity: activity}))
}

// --- models -----------------------------------------------------------------

const adminPerPage = 25

// ModelsData drives models.html.
type ModelsData struct {
	Models []*store.Model
	Brands []store.Brand
	Total  int
	Page   int
	Pages  int
	Query  string
	Status string
	Brand  string
}

// Models is GET /admin/models — search / filter / paginate via ListModels.
func (h *Handler) Models(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	status := r.URL.Query().Get("status")
	brand := r.URL.Query().Get("brand")
	page := pageParam(r)
	models, total, err := h.Store.ListModels(status, brand, q, 0, adminPerPage, (page-1)*adminPerPage)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	brands, _ := h.Store.Brands()
	pages := (total + adminPerPage - 1) / adminPerPage
	if pages < 1 {
		pages = 1
	}
	h.AdminRender(w, r, "models", h.page(r, "Models — Admin — ByteFlyo Shop",
		"Manage phone models.", "/admin/models",
		ModelsData{Models: models, Brands: brands, Total: total, Page: page, Pages: pages,
			Query: q, Status: status, Brand: brand}))
}

// ModelEditData drives model_edit.html.
type ModelEditData struct {
	Model      *store.Model
	Categories []store.Category
	Error      string
}

// ModelEdit is GET/POST /admin/models/{slug}/edit — edit model fields
// (including status). Prices are never edited in place: an optional price
// block on the form records a new price via store.RecordPrice, which
// appends to price_history.
func (h *Handler) ModelEdit(w http.ResponseWriter, r *http.Request) {
	slug := pathSlug(r, "slug", "/admin/models/")
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		h.renderModelEdit(w, r, m, "")
	case http.MethodPost:
		h.modelEditPost(w, r, m)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) modelEditPost(w http.ResponseWriter, r *http.Request, m *store.Model) {
	if !checkCSRF(w, r) {
		return
	}
	// Build the edited model from the form so a validation error can
	// re-render the page with the submitted values intact.
	edited := *m
	edited.Name = strings.TrimSpace(r.FormValue("name"))
	edited.Status = r.FormValue("status")
	edited.Chipset = strings.TrimSpace(r.FormValue("chipset"))
	edited.Display = strings.TrimSpace(r.FormValue("display"))
	edited.Battery = strings.TrimSpace(r.FormValue("battery"))
	edited.MainCamera = strings.TrimSpace(r.FormValue("main_camera"))
	edited.Variants = strings.TrimSpace(r.FormValue("variants"))
	edited.SourceURL = strings.TrimSpace(r.FormValue("source_url"))
	// Category: must be an existing category id, otherwise keep the current one.
	if cid, err := strconv.Atoi(strings.TrimSpace(r.FormValue("category_id"))); err == nil {
		if cats, err := h.Store.ListCategories(); err == nil {
			for _, c := range cats {
				if c.ID == cid {
					edited.CategoryID = cid
					break
				}
			}
		}
	}
	// Generic specs ("Label: value" per line). These are what the product
	// page shows for non-phone categories.
	edited.Specs = parseSpecsText(r.FormValue("specs_text"))
	specsJSON, _ := json.Marshal(edited.Specs)
	if y := strings.TrimSpace(r.FormValue("launch_year")); y != "" {
		n, err := strconv.Atoi(y)
		if err != nil || n < 1990 || n > 2035 {
			h.renderModelEdit(w, r, &edited, "Launch year must be between 1990 and 2035.")
			return
		}
		edited.LaunchYear = n
	}
	// Optional price block: validated before anything is written.
	variant := strings.TrimSpace(r.FormValue("price_variant"))
	official, err := parsePrice(r.FormValue("price_official"))
	if err != nil {
		h.renderModelEdit(w, r, &edited, "Official price: "+err.Error())
		return
	}
	unofficial, err := parsePrice(r.FormValue("price_unofficial"))
	if err != nil {
		h.renderModelEdit(w, r, &edited, "Unofficial price: "+err.Error())
		return
	}
	priceSource := strings.TrimSpace(r.FormValue("price_source"))
	if variant != "" && official == nil && unofficial == nil {
		h.renderModelEdit(w, r, &edited, "Enter an official or unofficial price for the new price record.")
		return
	}
	if edited.Name == "" {
		h.renderModelEdit(w, r, &edited, "Model name is required.")
		return
	}
	switch edited.Status {
	case "live", "discontinued", "upcoming":
	default:
		h.renderModelEdit(w, r, &edited, "Status must be live, discontinued or upcoming.")
		return
	}
	if _, err := h.Store.DB.Exec(`UPDATE models SET name=$1, launch_year=$2, status=$3,
		chipset=$4, display=$5, battery=$6, main_camera=$7, ram_storage_variants=$8,
		source_url=$9, category_id=$10, specs=$11::jsonb, updated_at=now() WHERE id=$12`,
		edited.Name, edited.LaunchYear, edited.Status, edited.Chipset, edited.Display,
		edited.Battery, edited.MainCamera, edited.Variants, edited.SourceURL,
		edited.CategoryID, string(specsJSON), m.ID); err != nil {
		msg := "Could not save the model."
		if strings.Contains(err.Error(), "duplicate") {
			msg = "A model with that name already exists for this brand."
		}
		h.renderModelEdit(w, r, &edited, msg)
		return
	}
	if variant != "" {
		if err := h.Store.RecordPrice(m.ID, variant, official, unofficial, priceSource); err != nil {
			h.renderModelEdit(w, r, &edited, "Model saved, but the price record failed: "+err.Error())
			return
		}
		h.logActivity(r, "price_record", m.Brand+" "+m.Name+" ("+variant+"): price recorded")
	}
	h.logActivity(r, "model_edit", m.Brand+" "+edited.Name+" ("+m.Slug+") updated")
	redirectToast(w, r, "/admin/models/"+m.Slug+"/edit", "Model saved")
}

func (h *Handler) renderModelEdit(w http.ResponseWriter, r *http.Request, m *store.Model, errMsg string) {
	categories, _ := h.Store.ListCategories()
	h.AdminRender(w, r, "model_edit", h.page(r, "Edit "+m.Brand+" "+m.Name+" — Admin — ByteFlyo Shop",
		"Edit model details.", "/admin/models/"+m.Slug+"/edit",
		ModelEditData{Model: m, Categories: categories, Error: errMsg}))
}

// parseSpecsText parses the admin specs textarea: one "Label: value" per
// line. Lines without a colon are ignored.
func parseSpecsText(text string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		i := strings.Index(line, ":")
		if i <= 0 {
			continue
		}
		label := strings.TrimSpace(line[:i])
		value := strings.TrimSpace(line[i+1:])
		if label != "" && value != "" {
			out[label] = value
		}
	}
	return out
}

// --- prices -----------------------------------------------------------------

// PriceHistoryRow is one price_history row joined to its model.
type PriceHistoryRow struct {
	ModelName  string
	ModelSlug  string
	Brand      string
	Variant    string
	Official   *int
	Unofficial *int
	Source     string
	RecordedAt time.Time
}

// PricesData drives prices.html.
type PricesData struct {
	History []PriceHistoryRow
	Error   string
}

func (h *Handler) recentPriceHistory(limit int) ([]PriceHistoryRow, error) {
	rows, err := h.Store.DB.Query(`SELECT m.name, m.slug, b.name, ph.variant,
		ph.official_price_bdt, ph.unofficial_price_bdt, ph.source_url, ph.recorded_at
		FROM price_history ph
		JOIN models m ON m.id = ph.model_id
		JOIN brands b ON b.id = m.brand_id
		ORDER BY ph.recorded_at DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PriceHistoryRow
	for rows.Next() {
		var p PriceHistoryRow
		var off, unoff sql.NullInt64
		if err := rows.Scan(&p.ModelName, &p.ModelSlug, &p.Brand, &p.Variant,
			&off, &unoff, &p.Source, &p.RecordedAt); err != nil {
			return nil, err
		}
		if off.Valid {
			v := int(off.Int64)
			p.Official = &v
		}
		if unoff.Valid {
			v := int(unoff.Int64)
			p.Unofficial = &v
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Prices is GET /admin/prices — price & history overview.
func (h *Handler) Prices(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	h.renderPrices(w, r, "")
}

func (h *Handler) renderPrices(w http.ResponseWriter, r *http.Request, errMsg string) {
	history, err := h.recentPriceHistory(50)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.AdminRender(w, r, "prices", h.page(r, "Prices — Admin — ByteFlyo Shop",
		"Record and review phone prices.", "/admin/prices",
		PricesData{History: history, Error: errMsg}))
}

// PriceRecord is POST /admin/prices/record — appends a price_history row
// (and upserts the variant) via store.RecordPrice. Never invents a price:
// empty fields stay NULL.
func (h *Handler) PriceRecord(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	if !checkCSRF(w, r) {
		return
	}
	slug := strings.TrimSpace(r.FormValue("model_slug"))
	variant := strings.TrimSpace(r.FormValue("variant"))
	source := strings.TrimSpace(r.FormValue("source_url"))
	official, err := parsePrice(r.FormValue("official"))
	if err != nil {
		h.renderPrices(w, r, "Official price: "+err.Error())
		return
	}
	unofficial, err := parsePrice(r.FormValue("unofficial"))
	if err != nil {
		h.renderPrices(w, r, "Unofficial price: "+err.Error())
		return
	}
	if slug == "" || variant == "" {
		h.renderPrices(w, r, "Model and variant are required.")
		return
	}
	if official == nil && unofficial == nil {
		h.renderPrices(w, r, "Enter an official or unofficial price.")
		return
	}
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			h.renderPrices(w, r, "No model with slug "+slug+".")
			return
		}
		h.serverError(w, r, err)
		return
	}
	if err := h.Store.RecordPrice(m.ID, variant, official, unofficial, source); err != nil {
		h.renderPrices(w, r, "Could not record the price: "+err.Error())
		return
	}
	h.logActivity(r, "price_record", m.Brand+" "+m.Name+" ("+variant+"): price recorded")
	redirectToast(w, r, "/admin/prices/"+m.Slug, "Price recorded for "+m.Brand+" "+m.Name)
}

// PriceDetailData drives price_detail.html.
type PriceDetailData struct {
	Model   *store.Model
	History []store.PricePoint
}

// PriceDetail is GET /admin/prices/{slug} — full price history for a model.
func (h *Handler) PriceDetail(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	slug := pathSlug(r, "slug", "/admin/prices/")
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	history, err := h.Store.PriceHistory(m.ID, 50)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.AdminRender(w, r, "price_detail", h.page(r,
		m.Brand+" "+m.Name+" price history — Admin — ByteFlyo Shop",
		"Price history for "+m.Brand+" "+m.Name+".", "/admin/prices/"+m.Slug,
		PriceDetailData{Model: m, History: history}))
}
