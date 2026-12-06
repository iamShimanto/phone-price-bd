// Remaining admin sections for ByteFlyo Shop: brands, lists, upcoming,
// guides, users, settings and the activity log.
//
// Role rules (enforced by RequireAdmin in admin.go):
//
//	writer      = guides only
//	editor      = brands, lists, upcoming, guides
//	super_admin = everything, including users and settings
//
// Every write is validated server-side, CSRF-checked, logged via
// store.LogActivity and redirects with ?toast= (see redirectToast).
package handlers

import (
	"database/sql"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"phonepricebd/internal/auth"
	"phonepricebd/internal/store"
)

// --- brands ---------------------------------------------------------------

// BrandsData drives brands.html.
type BrandsData struct {
	Brands []store.Brand
	Error  string
}

// Brands is GET/POST /admin/brands — list brands, toggle active, add a brand.
func (h *Handler) Brands(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.renderBrands(w, r, "")
	case http.MethodPost:
		h.brandsPost(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) renderBrands(w http.ResponseWriter, r *http.Request, errMsg string) {
	brands, err := h.Store.Brands()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.AdminRender(w, r, "brands", h.page(r, "Brands — Admin — ByteFlyo Shop",
		"Manage phone brands.", "/admin/brands", BrandsData{Brands: brands, Error: errMsg}))
}

func (h *Handler) brandsPost(w http.ResponseWriter, r *http.Request) {
	if !checkCSRF(w, r) {
		return
	}
	switch r.FormValue("action") {
	case "add":
		name := strings.TrimSpace(r.FormValue("name"))
		if name == "" {
			h.renderBrands(w, r, "Brand name is required.")
			return
		}
		if len(name) > 100 {
			h.renderBrands(w, r, "Brand name must be 100 characters or fewer.")
			return
		}
		slug := store.Slugify(name)
		if slug == "" {
			h.renderBrands(w, r, "Brand name must contain at least one letter or digit.")
			return
		}
		if _, err := h.Store.DB.Exec(`INSERT INTO brands(name, slug) VALUES ($1,$2)`, name, slug); err != nil {
			msg := "Could not add the brand."
			if strings.Contains(err.Error(), "duplicate") {
				msg = "A brand with that name already exists."
			}
			h.renderBrands(w, r, msg)
			return
		}
		h.logActivity(r, "brand_add", name+" ("+slug+") added")
		redirectToast(w, r, "/admin/brands", "Brand "+name+" added")
	case "toggle":
		id, err := strconv.Atoi(r.FormValue("id"))
		if err != nil || id < 1 {
			h.renderBrands(w, r, "Invalid brand.")
			return
		}
		var name string
		var active bool
		err = h.Store.DB.QueryRow(`UPDATE brands SET active = NOT active WHERE id=$1
			RETURNING name, active`, id).Scan(&name, &active)
		if err != nil {
			if err == sql.ErrNoRows {
				h.renderBrands(w, r, "No brand with that id.")
				return
			}
			h.serverError(w, r, err)
			return
		}
		state := "deactivated"
		if active {
			state = "activated"
		}
		h.logActivity(r, "brand_toggle", name+" "+state)
		redirectToast(w, r, "/admin/brands", "Brand "+name+" "+state)
	default:
		h.renderBrands(w, r, "Unknown action.")
	}
}

// --- lists ----------------------------------------------------------------

// AdminList is one row of the lists table.
type AdminList struct {
	ID       int
	Slug     string
	Title    string
	Kind     string
	MaxPrice *int
	Position int
}

// ListItemRow is one model in a list, in display order.
type ListItemRow struct {
	ModelID      int
	ModelSlug    string
	CategorySlug string
	Brand        string
	Name         string
	Position     int
	Official     *int
	Unofficial   *int
}

// CanonicalPath mirrors store.Model.CanonicalPath for list rows.
func (r ListItemRow) CanonicalPath() string {
	if r.CategorySlug == "phones" || r.CategorySlug == "" {
		return "/phone/" + r.ModelSlug
	}
	return "/product/" + r.ModelSlug
}

// ListsData drives lists.html.
type ListsData struct {
	Lists    []AdminList
	Selected *AdminList
	Items    []ListItemRow
	Error    string
}

// Lists is GET/POST /admin/lists — manage curated lists (budget / best /
// featured) and their items: create a list, add/remove a model, reorder.
func (h *Handler) Lists(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.renderLists(w, r, "")
	case http.MethodPost:
		h.listsPost(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) loadAdminLists() ([]AdminList, error) {
	rows, err := h.Store.DB.Query(`SELECT id, slug, title, kind, max_price_bdt, position
		FROM lists ORDER BY position, title`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AdminList
	for rows.Next() {
		var l AdminList
		var max sql.NullInt64
		if err := rows.Scan(&l.ID, &l.Slug, &l.Title, &l.Kind, &max, &l.Position); err != nil {
			return nil, err
		}
		if max.Valid {
			v := int(max.Int64)
			l.MaxPrice = &v
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

func (h *Handler) loadListItems(listID int) ([]ListItemRow, error) {
	rows, err := h.Store.DB.Query(`SELECT m.id, m.slug, c.slug, b.name, m.name, li.position,
		(SELECT v.official_price_bdt FROM variants v WHERE v.model_id=m.id ORDER BY v.id LIMIT 1),
		(SELECT v.unofficial_price_bdt FROM variants v WHERE v.model_id=m.id ORDER BY v.id LIMIT 1)
		FROM list_items li
		JOIN models m ON m.id=li.model_id
		JOIN categories c ON c.id=m.category_id
		JOIN brands b ON b.id=m.brand_id
		WHERE li.list_id=$1 ORDER BY li.position, m.name`, listID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ListItemRow
	for rows.Next() {
		var it ListItemRow
		var off, unoff sql.NullInt64
		if err := rows.Scan(&it.ModelID, &it.ModelSlug, &it.CategorySlug, &it.Brand, &it.Name,
			&it.Position, &off, &unoff); err != nil {
			return nil, err
		}
		if off.Valid {
			v := int(off.Int64)
			it.Official = &v
		}
		if unoff.Valid {
			v := int(unoff.Int64)
			it.Unofficial = &v
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func (h *Handler) renderLists(w http.ResponseWriter, r *http.Request, errMsg string) {
	lists, err := h.loadAdminLists()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	data := ListsData{Lists: lists, Error: errMsg}
	want := strings.TrimSpace(r.URL.Query().Get("list"))
	if want == "" && len(lists) > 0 {
		want = lists[0].Slug
	}
	for i := range lists {
		if lists[i].Slug == want {
			data.Selected = &lists[i]
			break
		}
	}
	if data.Selected != nil {
		items, err := h.loadListItems(data.Selected.ID)
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		data.Items = items
	}
	h.AdminRender(w, r, "lists", h.page(r, "Lists — Admin — ByteFlyo Shop",
		"Manage curated phone lists.", "/admin/lists", data))
}

func (h *Handler) listsPost(w http.ResponseWriter, r *http.Request) {
	if !checkCSRF(w, r) {
		return
	}
	switch r.FormValue("action") {
	case "create_list":
		title := strings.TrimSpace(r.FormValue("title"))
		kind := r.FormValue("kind")
		maxPrice, err := parsePrice(r.FormValue("max_price"))
		if err != nil {
			h.renderLists(w, r, "Maximum price: "+err.Error())
			return
		}
		if title == "" {
			h.renderLists(w, r, "List title is required.")
			return
		}
		switch kind {
		case "budget", "best", "featured":
		default:
			h.renderLists(w, r, "List kind must be budget, best or featured.")
			return
		}
		slug := store.Slugify(title)
		if slug == "" {
			h.renderLists(w, r, "List title must contain at least one letter or digit.")
			return
		}
		var pos int
		_ = h.Store.DB.QueryRow(`SELECT COALESCE(MAX(position), -1)+1 FROM lists`).Scan(&pos)
		if _, err := h.Store.DB.Exec(`INSERT INTO lists(slug, title, kind, max_price_bdt, position)
			VALUES ($1,$2,$3,$4,$5)`, slug, title, kind, maxPrice, pos); err != nil {
			msg := "Could not create the list."
			if strings.Contains(err.Error(), "duplicate") {
				msg = "A list with that title already exists."
			}
			h.renderLists(w, r, msg)
			return
		}
		h.logActivity(r, "list_create", title+" ("+slug+", "+kind+") created")
		redirectToast(w, r, "/admin/lists?list="+slug, "List "+title+" created")
	case "add_item":
		listID, err := strconv.Atoi(r.FormValue("list_id"))
		if err != nil || listID < 1 {
			h.renderLists(w, r, "Invalid list.")
			return
		}
		slug := strings.TrimSpace(r.FormValue("model_slug"))
		if slug == "" {
			h.renderLists(w, r, "Enter a model slug to add.")
			return
		}
		m, err := h.Store.ModelBySlug(slug)
		if err != nil {
			if err == sql.ErrNoRows {
				h.renderLists(w, r, "No model with slug "+slug+".")
				return
			}
			h.serverError(w, r, err)
			return
		}
		var pos int
		_ = h.Store.DB.QueryRow(`SELECT COALESCE(MAX(position), -1)+1 FROM list_items WHERE list_id=$1`, listID).Scan(&pos)
		if _, err := h.Store.DB.Exec(`INSERT INTO list_items(list_id, model_id, position)
			VALUES ($1,$2,$3)`, listID, m.ID, pos); err != nil {
			msg := "Could not add the model to the list."
			if strings.Contains(err.Error(), "duplicate") {
				msg = "That model is already in this list."
			}
			h.renderLists(w, r, msg)
			return
		}
		var listSlug string
		_ = h.Store.DB.QueryRow(`SELECT slug FROM lists WHERE id=$1`, listID).Scan(&listSlug)
		h.logActivity(r, "list_add", m.Brand+" "+m.Name+" added to list "+listSlug)
		redirectToast(w, r, "/admin/lists?list="+listSlug, m.Brand+" "+m.Name+" added to the list")
	case "remove_item":
		listID, modelID, ok := h.listItemIDs(r)
		if !ok {
			h.renderLists(w, r, "Invalid list or model.")
			return
		}
		if _, err := h.Store.DB.Exec(`DELETE FROM list_items WHERE list_id=$1 AND model_id=$2`, listID, modelID); err != nil {
			h.serverError(w, r, err)
			return
		}
		var listSlug string
		_ = h.Store.DB.QueryRow(`SELECT slug FROM lists WHERE id=$1`, listID).Scan(&listSlug)
		h.logActivity(r, "list_remove", "model removed from list "+listSlug)
		redirectToast(w, r, "/admin/lists?list="+listSlug, "Model removed from the list")
	case "move":
		listID, modelID, ok := h.listItemIDs(r)
		if !ok {
			h.renderLists(w, r, "Invalid list or model.")
			return
		}
		dir := r.FormValue("dir")
		if dir != "up" && dir != "down" {
			h.renderLists(w, r, "Invalid move direction.")
			return
		}
		var listSlug string
		_ = h.Store.DB.QueryRow(`SELECT slug FROM lists WHERE id=$1`, listID).Scan(&listSlug)
		moved, err := h.moveListItem(listID, modelID, dir == "up")
		if err != nil {
			h.serverError(w, r, err)
			return
		}
		if !moved {
			edge := "bottom"
			if dir == "up" {
				edge = "top"
			}
			redirectToast(w, r, "/admin/lists?list="+listSlug, "Already at the "+edge+" of the list")
			return
		}
		h.logActivity(r, "list_reorder", "model moved "+dir+" in list "+listSlug)
		redirectToast(w, r, "/admin/lists?list="+listSlug, "List order updated")
	default:
		h.renderLists(w, r, "Unknown action.")
	}
}

func (h *Handler) listItemIDs(r *http.Request) (listID, modelID int, ok bool) {
	listID, err1 := strconv.Atoi(r.FormValue("list_id"))
	modelID, err2 := strconv.Atoi(r.FormValue("model_id"))
	if err1 != nil || err2 != nil || listID < 1 || modelID < 1 {
		return 0, 0, false
	}
	return listID, modelID, true
}

// moveListItem swaps the item with its neighbour above (up=true) or below.
// Returns false when there is no neighbour in that direction.
func (h *Handler) moveListItem(listID, modelID int, up bool) (bool, error) {
	tx, err := h.Store.DB.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	var cur int
	if err := tx.QueryRow(`SELECT position FROM list_items WHERE list_id=$1 AND model_id=$2`,
		listID, modelID).Scan(&cur); err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	var nbModel, nbPos int
	var q string
	if up {
		q = `SELECT model_id, position FROM list_items WHERE list_id=$1 AND position < $2
			ORDER BY position DESC LIMIT 1`
	} else {
		q = `SELECT model_id, position FROM list_items WHERE list_id=$1 AND position > $2
			ORDER BY position ASC LIMIT 1`
	}
	if err := tx.QueryRow(q, listID, cur).Scan(&nbModel, &nbPos); err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	if _, err := tx.Exec(`UPDATE list_items SET position=$1 WHERE list_id=$2 AND model_id=$3`,
		nbPos, listID, modelID); err != nil {
		return false, err
	}
	if _, err := tx.Exec(`UPDATE list_items SET position=$1 WHERE list_id=$2 AND model_id=$3`,
		cur, listID, nbModel); err != nil {
		return false, err
	}
	return true, tx.Commit()
}

// --- upcoming -------------------------------------------------------------

// UpcomingRow is one row of the upcoming table (admin view).
type UpcomingRow struct {
	ID         int
	ModelID    sql.NullInt64
	Name       string
	Brand      string
	Expected   string
	PriceRange string
	Alerts     int
	Status     string
}

// UpcomingData drives upcoming.html.
type UpcomingData struct {
	Rows  []UpcomingRow
	Edit  *UpcomingRow
	Error string
}

// UpcomingAdmin is GET/POST /admin/upcoming — list upcoming phones, add/edit
// a row, and mark a phone live when it launches.
func (h *Handler) UpcomingAdmin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.renderUpcoming(w, r, "")
	case http.MethodPost:
		h.upcomingPost(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) loadUpcomingRows() ([]UpcomingRow, error) {
	rows, err := h.Store.DB.Query(`SELECT id, model_id, name, brand, expected_date,
		price_range, alert_count, status FROM upcoming ORDER BY created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UpcomingRow
	for rows.Next() {
		var u UpcomingRow
		if err := rows.Scan(&u.ID, &u.ModelID, &u.Name, &u.Brand, &u.Expected,
			&u.PriceRange, &u.Alerts, &u.Status); err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (h *Handler) renderUpcoming(w http.ResponseWriter, r *http.Request, errMsg string) {
	rows, err := h.loadUpcomingRows()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	data := UpcomingData{Rows: rows, Error: errMsg}
	if id, err := strconv.Atoi(r.URL.Query().Get("edit")); err == nil && id > 0 {
		for i := range rows {
			if rows[i].ID == id {
				data.Edit = &rows[i]
				break
			}
		}
	}
	h.AdminRender(w, r, "upcoming", h.page(r, "Upcoming phones — Admin — ByteFlyo Shop",
		"Manage upcoming phones.", "/admin/upcoming", data))
}

func (h *Handler) upcomingPost(w http.ResponseWriter, r *http.Request) {
	if !checkCSRF(w, r) {
		return
	}
	switch r.FormValue("action") {
	case "save":
		h.upcomingSave(w, r)
	case "mark_live":
		id, err := strconv.Atoi(r.FormValue("id"))
		if err != nil || id < 1 {
			h.renderUpcoming(w, r, "Invalid upcoming phone.")
			return
		}
		var name, status string
		err = h.Store.DB.QueryRow(`UPDATE upcoming SET status='live' WHERE id=$1
			RETURNING name, status`, id).Scan(&name, &status)
		if err != nil {
			if err == sql.ErrNoRows {
				h.renderUpcoming(w, r, "No upcoming phone with that id.")
				return
			}
			h.serverError(w, r, err)
			return
		}
		h.logActivity(r, "upcoming_live", name+" marked live")
		redirectToast(w, r, "/admin/upcoming", name+" marked live")
	default:
		h.renderUpcoming(w, r, "Unknown action.")
	}
}

// upcomingSave inserts a new upcoming row (id empty) or updates an existing
// one. Price range is free text entered by the editor — never invented here.
func (h *Handler) upcomingSave(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimSpace(r.FormValue("name"))
	brand := strings.TrimSpace(r.FormValue("brand"))
	expected := strings.TrimSpace(r.FormValue("expected_date"))
	priceRange := strings.TrimSpace(r.FormValue("price_range"))
	modelSlug := strings.TrimSpace(r.FormValue("model_slug"))
	if name == "" {
		h.renderUpcoming(w, r, "Phone name is required.")
		return
	}
	var modelID sql.NullInt64
	if modelSlug != "" {
		m, err := h.Store.ModelBySlug(modelSlug)
		if err != nil {
			if err == sql.ErrNoRows {
				h.renderUpcoming(w, r, "No model with slug "+modelSlug+".")
				return
			}
			h.serverError(w, r, err)
			return
		}
		modelID = sql.NullInt64{Int64: int64(m.ID), Valid: true}
	}
	id, _ := strconv.Atoi(r.FormValue("id"))
	if id > 0 {
		if _, err := h.Store.DB.Exec(`UPDATE upcoming SET model_id=$1, name=$2, brand=$3,
			expected_date=$4, price_range=$5 WHERE id=$6`,
			modelID, name, brand, expected, priceRange, id); err != nil {
			h.renderUpcoming(w, r, "Could not save the upcoming phone.")
			return
		}
		h.logActivity(r, "upcoming_edit", name+" ("+brand+") updated")
		redirectToast(w, r, "/admin/upcoming", "Upcoming phone saved")
		return
	}
	if _, err := h.Store.DB.Exec(`INSERT INTO upcoming(model_id, name, brand, expected_date, price_range)
		VALUES ($1,$2,$3,$4,$5)`, modelID, name, brand, expected, priceRange); err != nil {
		h.renderUpcoming(w, r, "Could not add the upcoming phone.")
		return
	}
	h.logActivity(r, "upcoming_add", name+" ("+brand+") added")
	redirectToast(w, r, "/admin/upcoming", "Upcoming phone "+name+" added")
}

// --- guides ---------------------------------------------------------------

// GuidesData drives guides.html.
type GuidesData struct {
	Guides []store.Guide
	Error  string
}

// GuidesAdmin is GET /admin/guides — list all guides (drafts included).
func (h *Handler) GuidesAdmin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	h.renderGuides(w, r, "")
}

func (h *Handler) renderGuides(w http.ResponseWriter, r *http.Request, errMsg string) {
	guides, err := h.Store.Guides()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.AdminRender(w, r, "guides", h.page(r, "Guides — Admin — ByteFlyo Shop",
		"Manage buying guides.", "/admin/guides", GuidesData{Guides: guides, Error: errMsg}))
}

// GuideEditData drives guide_edit.html.
type GuideEditData struct {
	Guide *store.Guide
	IsNew bool
	Error string
}

// GuideEdit is GET/POST /admin/guides/{slug}/edit — edit a guide's title,
// body and status, or create a new one at /admin/guides/new/edit.
func (h *Handler) GuideEdit(w http.ResponseWriter, r *http.Request) {
	slug := pathSlug(r, "slug", "/admin/guides/")
	switch r.Method {
	case http.MethodGet:
		if slug == "new" {
			h.AdminRender(w, r, "guide_edit", h.page(r, "New guide — Admin — ByteFlyo Shop",
				"Write a new buying guide.", "/admin/guides/new/edit",
				GuideEditData{Guide: &store.Guide{Status: "draft"}, IsNew: true}))
			return
		}
		g, err := h.Store.GuideBySlug(slug)
		if err != nil {
			if err == sql.ErrNoRows {
				http.NotFound(w, r)
				return
			}
			h.serverError(w, r, err)
			return
		}
		h.renderGuideEdit(w, r, g, false, "")
	case http.MethodPost:
		h.guideEditPost(w, r, slug)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) renderGuideEdit(w http.ResponseWriter, r *http.Request, g *store.Guide, isNew bool, errMsg string) {
	title := "Edit " + g.Title
	path := "/admin/guides/" + g.Slug + "/edit"
	if isNew {
		title = "New guide"
		path = "/admin/guides/new/edit"
	}
	h.AdminRender(w, r, "guide_edit", h.page(r, title+" — Admin — ByteFlyo Shop",
		"Edit a buying guide.", path, GuideEditData{Guide: g, IsNew: isNew, Error: errMsg}))
}

func (h *Handler) guideEditPost(w http.ResponseWriter, r *http.Request, slug string) {
	if !checkCSRF(w, r) {
		return
	}
	title := strings.TrimSpace(r.FormValue("title"))
	body := strings.TrimSpace(r.FormValue("body"))
	status := r.FormValue("status")
	if title == "" {
		g := &store.Guide{Slug: slug, Title: title, Body: body, Status: status}
		h.renderGuideEdit(w, r, g, slug == "new", "Guide title is required.")
		return
	}
	switch status {
	case "draft", "published":
	default:
		g := &store.Guide{Slug: slug, Title: title, Body: body, Status: status}
		h.renderGuideEdit(w, r, g, slug == "new", "Status must be draft or published.")
		return
	}
	if slug == "new" {
		newSlug := store.Slugify(strings.TrimSpace(r.FormValue("slug")))
		if newSlug == "" {
			newSlug = store.Slugify(title)
		}
		if newSlug == "" {
			g := &store.Guide{Title: title, Body: body, Status: status}
			h.renderGuideEdit(w, r, g, true, "Guide title must contain at least one letter or digit.")
			return
		}
		if _, err := h.Store.DB.Exec(`INSERT INTO guides(slug, title, body, status) VALUES ($1,$2,$3,$4)`,
			newSlug, title, body, status); err != nil {
			msg := "Could not create the guide."
			if strings.Contains(err.Error(), "duplicate") {
				msg = "A guide with that slug already exists."
			}
			g := &store.Guide{Slug: newSlug, Title: title, Body: body, Status: status}
			h.renderGuideEdit(w, r, g, true, msg)
			return
		}
		h.logActivity(r, "guide_create", title+" ("+newSlug+", "+status+") created")
		redirectToast(w, r, "/admin/guides/"+newSlug+"/edit", "Guide "+title+" created")
		return
	}
	if _, err := h.Store.DB.Exec(`UPDATE guides SET title=$1, body=$2, status=$3, updated_at=now()
		WHERE slug=$4`, title, body, status, slug); err != nil {
		g := &store.Guide{Slug: slug, Title: title, Body: body, Status: status}
		h.renderGuideEdit(w, r, g, false, "Could not save the guide.")
		return
	}
	h.logActivity(r, "guide_edit", title+" ("+slug+", "+status+") updated")
	redirectToast(w, r, "/admin/guides/"+slug+"/edit", "Guide saved")
}

// --- users ----------------------------------------------------------------

// AdminUserRow is one row of the users table (admin view).
type AdminUserRow struct {
	ID             int
	Username       string
	Role           string
	FailedAttempts int
	LockedUntil    sql.NullTime
	CreatedAt      time.Time
}

// UsersData drives users.html.
type UsersData struct {
	Users  []AdminUserRow
	SelfID int
	Error  string
}

var validUsername = regexp.MustCompile(`^[A-Za-z0-9_.-]{3,32}$`)

// UsersAdmin is GET/POST /admin/users (super_admin only) — list users,
// create a user, change a role, lock/unlock an account.
func (h *Handler) UsersAdmin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.renderUsers(w, r, "")
	case http.MethodPost:
		h.usersPost(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) renderUsers(w http.ResponseWriter, r *http.Request, errMsg string) {
	rows, err := h.Store.DB.Query(`SELECT id, username, role, failed_attempts, locked_until, created_at
		FROM users ORDER BY created_at`)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	defer rows.Close()
	var users []AdminUserRow
	for rows.Next() {
		var u AdminUserRow
		if err := rows.Scan(&u.ID, &u.Username, &u.Role, &u.FailedAttempts, &u.LockedUntil, &u.CreatedAt); err != nil {
			h.serverError(w, r, err)
			return
		}
		users = append(users, u)
	}
	if err := rows.Err(); err != nil {
		h.serverError(w, r, err)
		return
	}
	selfID := 0
	if me := h.adminUser(r); me != nil {
		selfID = me.ID
	}
	h.AdminRender(w, r, "users", h.page(r, "Users — Admin — ByteFlyo Shop",
		"Manage admin users.", "/admin/users", UsersData{Users: users, SelfID: selfID, Error: errMsg}))
}

func (h *Handler) usersPost(w http.ResponseWriter, r *http.Request) {
	if !checkCSRF(w, r) {
		return
	}
	switch r.FormValue("action") {
	case "create":
		username := strings.TrimSpace(r.FormValue("username"))
		password := r.FormValue("password")
		role := r.FormValue("role")
		if !validUsername.MatchString(username) {
			h.renderUsers(w, r, "Username must be 3–32 characters: letters, digits, _ . - only.")
			return
		}
		if len(password) < 8 {
			h.renderUsers(w, r, "Password must be at least 8 characters.")
			return
		}
		switch role {
		case roleSuperAdmin, roleEditor, roleWriter:
		default:
			h.renderUsers(w, r, "Role must be super_admin, editor or writer.")
			return
		}
		hash, err := auth.HashPassword(password)
		if err != nil {
			h.renderUsers(w, r, "Could not create the user.")
			return
		}
		if _, err := h.Store.DB.Exec(`INSERT INTO users(username, password_hash, role) VALUES ($1,$2,$3)`,
			username, hash, role); err != nil {
			msg := "Could not create the user."
			if strings.Contains(err.Error(), "duplicate") {
				msg = "A user with that username already exists."
			}
			h.renderUsers(w, r, msg)
			return
		}
		h.logActivity(r, "user_create", username+" ("+role+") created")
		redirectToast(w, r, "/admin/users", "User "+username+" created")
	case "role":
		id, err := strconv.Atoi(r.FormValue("id"))
		if err != nil || id < 1 {
			h.renderUsers(w, r, "Invalid user.")
			return
		}
		if me := h.adminUser(r); me != nil && me.ID == id {
			h.renderUsers(w, r, "You cannot change your own role.")
			return
		}
		role := r.FormValue("role")
		switch role {
		case roleSuperAdmin, roleEditor, roleWriter:
		default:
			h.renderUsers(w, r, "Role must be super_admin, editor or writer.")
			return
		}
		var username string
		err = h.Store.DB.QueryRow(`UPDATE users SET role=$1 WHERE id=$2 RETURNING username`, role, id).Scan(&username)
		if err != nil {
			if err == sql.ErrNoRows {
				h.renderUsers(w, r, "No user with that id.")
				return
			}
			h.serverError(w, r, err)
			return
		}
		h.logActivity(r, "user_role", username+" role changed to "+role)
		redirectToast(w, r, "/admin/users", "Role updated for "+username)
	case "lock", "unlock":
		id, err := strconv.Atoi(r.FormValue("id"))
		if err != nil || id < 1 {
			h.renderUsers(w, r, "Invalid user.")
			return
		}
		if me := h.adminUser(r); me != nil && me.ID == id {
			h.renderUsers(w, r, "You cannot lock your own account.")
			return
		}
		var username string
		var q string
		if r.FormValue("action") == "lock" {
			q = `UPDATE users SET locked_until = now() + interval '24 hours', failed_attempts = 0
				WHERE id=$1 RETURNING username`
		} else {
			q = `UPDATE users SET locked_until = NULL, failed_attempts = 0
				WHERE id=$1 RETURNING username`
		}
		if err := h.Store.DB.QueryRow(q, id).Scan(&username); err != nil {
			if err == sql.ErrNoRows {
				h.renderUsers(w, r, "No user with that id.")
				return
			}
			h.serverError(w, r, err)
			return
		}
		verb := "locked for 24 hours"
		if r.FormValue("action") == "unlock" {
			verb = "unlocked"
		}
		h.logActivity(r, "user_"+r.FormValue("action"), username+" "+verb)
		redirectToast(w, r, "/admin/users", "User "+username+" "+verb)
	default:
		h.renderUsers(w, r, "Unknown action.")
	}
}

// --- settings -------------------------------------------------------------

// SettingsData drives settings.html.
type SettingsData struct {
	SiteName    string
	SiteTagline string
	AdsEnabled  bool
	Maintenance bool
	GAID        string
	Error       string
}

// SettingsAdmin is GET/POST /admin/settings (super_admin only).
func (h *Handler) SettingsAdmin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.renderSettings(w, r, "")
	case http.MethodPost:
		h.settingsPost(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) renderSettings(w http.ResponseWriter, r *http.Request, errMsg string) {
	h.AdminRender(w, r, "settings", h.page(r, "Settings — Admin — ByteFlyo Shop",
		"Site settings.", "/admin/settings", SettingsData{
			SiteName:    h.Store.Setting("site_name"),
			SiteTagline: h.Store.Setting("site_tagline"),
			AdsEnabled:  h.Store.Setting("ads_enabled") == "true",
			Maintenance: h.Store.Setting("maintenance") == "true",
			GAID:        h.Store.Setting("ga_id"),
			Error:       errMsg,
		}))
}

func (h *Handler) settingsPost(w http.ResponseWriter, r *http.Request) {
	if !checkCSRF(w, r) {
		return
	}
	name := strings.TrimSpace(r.FormValue("site_name"))
	tagline := strings.TrimSpace(r.FormValue("site_tagline"))
	gaID := strings.TrimSpace(r.FormValue("ga_id"))
	ads := "false"
	if r.FormValue("ads_enabled") != "" {
		ads = "true"
	}
	maint := "false"
	if r.FormValue("maintenance") != "" {
		maint = "true"
	}
	if name == "" {
		h.renderSettings(w, r, "Site name is required.")
		return
	}
	if gaID != "" && (!strings.HasPrefix(gaID, "G-") || len(gaID) < 8) {
		h.renderSettings(w, r, "Google Analytics ID must look like G-XXXXXXXXXX, or be left empty.")
		return
	}
	vals := map[string]string{
		"site_name":    name,
		"site_tagline": tagline,
		"ads_enabled":  ads,
		"maintenance":  maint,
		"ga_id":        gaID,
	}
	for k, v := range vals {
		if err := h.Store.SetSetting(k, v); err != nil {
			h.serverError(w, r, err)
			return
		}
	}
	h.logActivity(r, "settings_save", "site settings updated")
	redirectToast(w, r, "/admin/settings", "Settings saved")
}

// --- activity -------------------------------------------------------------

// ActivityAdminData drives activity.html.
type ActivityAdminData struct {
	Rows  []ActivityRow
	Total int
	Page  int
	Pages int
}

// ActivityAdmin is GET /admin/activity — paginated activity log.
func (h *Handler) ActivityAdmin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	page := pageParam(r)
	var total int
	if err := h.Store.DB.QueryRow(`SELECT count(*) FROM activity_log`).Scan(&total); err != nil {
		h.serverError(w, r, err)
		return
	}
	rows, err := h.Store.DB.Query(`SELECT a.action, a.detail, COALESCE(u.username, ''), a.created_at
		FROM activity_log a LEFT JOIN users u ON u.id = a.user_id
		ORDER BY a.created_at DESC LIMIT $1 OFFSET $2`, adminPerPage, (page-1)*adminPerPage)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	defer rows.Close()
	var out []ActivityRow
	for rows.Next() {
		var a ActivityRow
		if err := rows.Scan(&a.Action, &a.Detail, &a.Username, &a.CreatedAt); err != nil {
			h.serverError(w, r, err)
			return
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		h.serverError(w, r, err)
		return
	}
	pages := (total + adminPerPage - 1) / adminPerPage
	if pages < 1 {
		pages = 1
	}
	h.AdminRender(w, r, "activity", h.page(r, "Activity log — Admin — ByteFlyo Shop",
		"Every admin action, newest first.", "/admin/activity",
		ActivityAdminData{Rows: out, Total: total, Page: page, Pages: pages}))
}
