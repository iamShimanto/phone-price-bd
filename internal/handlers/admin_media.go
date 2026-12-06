// Admin media: model photo gallery management.
//
// Routes (registered in AdminRoutes, admin.go): GET/POST /admin/media,
// GET /admin/media/{slug}, POST /admin/media/{slug}/upload, plus
// GET /admin/media/preview/{token}/{size} which serves the before/after
// preview files for an upload that has not been saved yet.
//
// Roles: editor + super_admin (writer excluded — photos are model data,
// like prices, not guides).
//
// Upload flow (two-step, preview before save):
//  1. POST action=preview with a multipart image (max 10 MB):
//     images.ProcessUpload runs, the processed variants are written to a
//     temp dir keyed by a signed preview token (15 min expiry, see below)
//     and the preview page shows original vs processed (thumb / medium /
//     large with dimensions, file sizes and quality). Nothing is stored
//     in R2/local storage and no DB row is written yet.
//  2. POST action=confirm with the token: the token is verified, each
//     DISTINCT storage payload is uploaded ONCE (variants with
//     Reused=true share the original key, so the original bytes are
//     uploaded once and the sizes point at that key — see gallery.go),
//     one product_images row is inserted (key = the large variant's key),
//     activity is logged and the admin is redirected with ?toast=.
//
// The preview token is "<rand-hex>.<hmac-hex>": rand is 16 crypto-random
// bytes, hmac is HMAC-SHA256 over rand with a process-random key made at
// startup, so a token cannot be forged or guessed. The temp dir lives
// under os.TempDir()/ppbd-media-preview/<rand-hex> and holds meta.json
// plus one file per variant name ("original", "thumb", "medium",
// "large"). Expired dirs are swept (best effort) on every new preview.
package handlers

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"phonepricebd/internal/images"
	"phonepricebd/internal/store"
)

// previewTTL is how long an unconfirmed upload preview lives server-side.
const previewTTL = 15 * time.Minute

var previewSigningKey = func() []byte {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // process-random; a failure still yields a usable key
	return b
}()

func previewDir(tokenID string) string {
	return filepath.Join(os.TempDir(), "ppbd-media-preview", tokenID)
}

func newPreviewToken() (token, tokenID string, err error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", "", fmt.Errorf("preview token: %w", err)
	}
	tokenID = hex.EncodeToString(b)
	mac := hmac.New(sha256.New, previewSigningKey)
	mac.Write([]byte(tokenID))
	sig := hex.EncodeToString(mac.Sum(nil))
	return tokenID + "." + sig, tokenID, nil
}

func validPreviewToken(token string) (string, bool) {
	id, sig, ok := strings.Cut(token, ".")
	if !ok || id == "" || sig == "" {
		return "", false
	}
	mac := hmac.New(sha256.New, previewSigningKey)
	mac.Write([]byte(id))
	want := hex.EncodeToString(mac.Sum(nil))
	if hmac.Equal([]byte(sig), []byte(want)) {
		return id, true
	}
	return "", false
}

// previewVariant is one processed size as stored in the preview temp dir.
type previewVariant struct {
	Name        string `json:"name"`
	Key         string `json:"key"`
	Width       int    `json:"width"`
	Height      int    `json:"height"`
	Bytes       int    `json:"bytes"`
	Quality     int    `json:"quality"`
	Format      string `json:"format"`
	Reused      bool   `json:"reused"`
	ContentType string `json:"content_type"`
}

// previewMeta is meta.json in a preview temp dir.
type previewMeta struct {
	ModelSlug string           `json:"model_slug"`
	Colour    string           `json:"colour"`
	SourceURL string           `json:"source_url"`
	CreatedAt time.Time        `json:"created_at"`
	Variants  []previewVariant `json:"variants"`
}

func (m *previewMeta) variant(name string) (previewVariant, bool) {
	for _, v := range m.Variants {
		if v.Name == name {
			return v, true
		}
	}
	return previewVariant{}, false
}

func writePreviewMeta(dir string, meta *previewMeta) error {
	b, err := json.Marshal(meta)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "meta.json"), b, 0o600)
}

func readPreviewMeta(tokenID string) (*previewMeta, error) {
	b, err := os.ReadFile(filepath.Join(previewDir(tokenID), "meta.json"))
	if err != nil {
		return nil, err
	}
	var meta previewMeta
	if err := json.Unmarshal(b, &meta); err != nil {
		return nil, err
	}
	if time.Since(meta.CreatedAt) > previewTTL {
		return nil, fmt.Errorf("preview expired")
	}
	return &meta, nil
}

// sweepExpiredPreviews removes preview dirs older than previewTTL.
func sweepExpiredPreviews() {
	root := filepath.Join(os.TempDir(), "ppbd-media-preview")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		// readPreviewMeta errors on unreadable AND expired metas, so
		// this drops stale dirs and nothing else.
		if _, err := readPreviewMeta(e.Name()); err != nil {
			_ = os.RemoveAll(filepath.Join(root, e.Name()))
		}
	}
}

// storageKeysForImage returns every storage key that belongs to one
// stored image row, for deletion. From a "large/<base>.webp" key the
// thumb/medium keys are derived by prefix swap (see gallery.go); the
// original key is "original/<base>.<ext>" with an unknown extension, so
// all three accepted extensions are attempted — Delete is a no-op for a
// missing key. From an "original/..." key there is only the one object.
func storageKeysForImage(key string) []string {
	if strings.HasPrefix(key, "large/") {
		base := strings.TrimPrefix(key, "large/")
		stem := strings.TrimSuffix(base, ".webp")
		return []string{
			key,
			"thumb/" + base,
			"medium/" + base,
			"original/" + stem + ".jpg",
			"original/" + stem + ".png",
			"original/" + stem + ".webp",
		}
	}
	return []string{key}
}

func formatBytes(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	default:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
	}
}

// --- overview ---------------------------------------------------------------

// MediaRow is one model on the media overview: its photo count and the
// URL of its primary (or first) image, "" when storage is unconfigured.
type MediaRow struct {
	Model    *store.Model
	Count    int
	ThumbURL string
}

// MediaData drives admin/media.html.
type MediaData struct {
	WithImages int
	With2Plus  int
	Zero       int
	Models     []MediaRow // models that have at least one image
	Missing    []*store.Model
}

// Media is GET /admin/media (overview: gallery grid of models with
// images + counts + models missing images) and POST /admin/media (image
// actions from the per-model page: set-primary, move-up, move-down,
// delete). Writer is excluded by the route registration.
func (h *Handler) Media(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		h.mediaOverview(w, r)
	case http.MethodPost:
		h.mediaAction(w, r)
	default:
		methodNotAllowed(w)
	}
}

func (h *Handler) mediaOverview(w http.ResponseWriter, r *http.Request) {
	withImages, with2plus, zero, err := h.Store.ImageCounts()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	models, _, err := h.Store.ListModels("", "", "", 0, 5000, 0)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	counts := map[int]int{}
	if rows, err := h.Store.DB.Query(`SELECT model_id, count(*) FROM product_images GROUP BY model_id`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id, n int
			if err := rows.Scan(&id, &n); err == nil {
				counts[id] = n
			}
		}
	}
	// Primary (or first) image key per model, for the grid thumbnails.
	thumbs := map[int]string{}
	if rows, err := h.Store.DB.Query(`SELECT DISTINCT ON (model_id) model_id, image_key
		FROM product_images ORDER BY model_id, is_primary DESC, sort_order, id`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var id int
			var key string
			if err := rows.Scan(&id, &key); err == nil {
				thumbs[id] = key
			}
		}
	}
	data := MediaData{WithImages: withImages, With2Plus: with2plus, Zero: zero}
	for _, m := range models {
		n := counts[m.ID]
		if n == 0 {
			data.Missing = append(data.Missing, m)
			continue
		}
		row := MediaRow{Model: m, Count: n}
		if key := thumbs[m.ID]; key != "" {
			row.ThumbURL = imageURL(store.ProductImage{Key: key})
		}
		data.Models = append(data.Models, row)
	}
	h.AdminRender(w, r, "media", h.page(r, "Media — Admin — ByteFlyo Shop",
		"Model photos: coverage, gallery and missing images.", "/admin/media", data))
}

// mediaAction handles the per-model image actions. The form posts here
// (POST /admin/media) and redirects back to /admin/media/{slug}.
func (h *Handler) mediaAction(w http.ResponseWriter, r *http.Request) {
	if !checkCSRF(w, r) {
		return
	}
	slug := strings.TrimSpace(r.FormValue("model_slug"))
	action := r.FormValue("action")
	imageID, err := strconv.Atoi(r.FormValue("image_id"))
	if err != nil || imageID < 1 || slug == "" {
		http.Error(w, "Invalid image action.", http.StatusBadRequest)
		return
	}
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	back := "/admin/media/" + m.Slug
	switch action {
	case "set-primary":
		if err := h.Store.SetPrimary(imageID, m.ID); err != nil {
			h.serverError(w, r, err)
			return
		}
		h.logActivity(r, "media_primary", m.Brand+" "+m.Name+": primary photo set (image "+strconv.Itoa(imageID)+")")
		redirectToast(w, r, back, "Primary photo set")
	case "move-up", "move-down":
		if err := h.moveImage(m.ID, imageID, action == "move-up"); err != nil {
			h.serverError(w, r, err)
			return
		}
		h.logActivity(r, "media_reorder", m.Brand+" "+m.Name+": photo "+strconv.Itoa(imageID)+" moved "+strings.TrimPrefix(action, "move-"))
		redirectToast(w, r, back, "Photo order updated")
	case "delete":
		if err := h.deleteImage(w, r, m, imageID); err != nil {
			return // deleteImage already wrote the response on error
		}
		redirectToast(w, r, back, "Photo deleted")
	default:
		http.Error(w, "Unknown image action.", http.StatusBadRequest)
	}
}

// moveImage swaps one image with its neighbour (up = earlier in display
// order) and renumbers the whole model gapless, so equal sort_order
// values can never wedge the order.
func (h *Handler) moveImage(modelID, imageID int, up bool) error {
	imgs, err := h.Store.ImagesForModel(modelID)
	if err != nil {
		return err
	}
	idx := -1
	for i, img := range imgs {
		if img.ID == imageID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return fmt.Errorf("image %d not found for model %d", imageID, modelID)
	}
	swap := idx - 1
	if !up {
		swap = idx + 1
	}
	if swap < 0 || swap >= len(imgs) {
		return nil // already at the end: nothing to do
	}
	imgs[idx], imgs[swap] = imgs[swap], imgs[idx]
	for i, img := range imgs {
		if err := h.Store.ReorderImage(img.ID, modelID, i); err != nil {
			return err
		}
	}
	return nil
}

// deleteImage removes the DB row (verifying the image belongs to this
// model first) and then deletes every storage object for it. Storage
// failures are logged, not fatal — the DB row is already gone.
func (h *Handler) deleteImage(w http.ResponseWriter, r *http.Request, m *store.Model, imageID int) error {
	imgs, err := h.Store.ImagesForModel(m.ID)
	if err != nil {
		h.serverError(w, r, err)
		return err
	}
	found := false
	for _, img := range imgs {
		if img.ID == imageID {
			found = true
			break
		}
	}
	if !found {
		http.NotFound(w, r)
		return fmt.Errorf("image %d not found for model %d", imageID, m.ID)
	}
	key, err := h.Store.DeleteImage(imageID)
	if err != nil {
		h.serverError(w, r, err)
		return err
	}
	if s := storage(); s != nil {
		for _, k := range storageKeysForImage(key) {
			if err := s.Delete(r.Context(), k); err != nil {
				slog.Warn("media delete: storage object not removed", "key", k, "err", err)
			}
		}
	}
	h.logActivity(r, "media_delete", m.Brand+" "+m.Name+": photo deleted ("+key+")")
	return nil
}

// --- per-model page ---------------------------------------------------------

// MediaModelData drives admin/media_model.html.
type MediaModelData struct {
	Model  *store.Model
	Images []store.ProductImage
	Error  string
}

// MediaModel is GET /admin/media/{slug} — one model's images with
// reorder up/down, set primary, delete, and the upload form.
func (h *Handler) MediaModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	slug := pathSlug(r, "slug", "/admin/media/")
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	h.renderMediaModel(w, r, m, "")
}

func (h *Handler) renderMediaModel(w http.ResponseWriter, r *http.Request, m *store.Model, errMsg string) {
	imgs, err := h.Store.ImagesForModel(m.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	h.AdminRender(w, r, "media_model", h.page(r,
		m.Brand+" "+m.Name+" photos — Admin — ByteFlyo Shop",
		"Photos for "+m.Brand+" "+m.Name+".", "/admin/media/"+m.Slug,
		MediaModelData{Model: m, Images: imgs, Error: errMsg}))
}

// --- upload (preview + confirm) ---------------------------------------------

// MediaUpload is POST /admin/media/{slug}/upload — the two-step upload:
// action=preview renders the before/after preview, action=confirm saves.
func (h *Handler) MediaUpload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		methodNotAllowed(w)
		return
	}
	// Parse the multipart body first (checkCSRF's ParseForm would
	// otherwise parse it with the default 32 MB memory limit).
	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/form-data") {
		if err := r.ParseMultipartForm(images.MaxUploadBytes); err != nil {
			http.Error(w, "Could not read the upload. Please try again.", http.StatusBadRequest)
			return
		}
	}
	if !checkCSRF(w, r) {
		return
	}
	slug := strings.TrimSuffix(pathSlug(r, "slug", "/admin/media/"), "/upload")
	m, err := h.Store.ModelBySlug(slug)
	if err != nil {
		if err == sql.ErrNoRows {
			http.NotFound(w, r)
			return
		}
		h.serverError(w, r, err)
		return
	}
	switch r.FormValue("action") {
	case "preview":
		h.mediaUploadPreview(w, r, m)
	case "confirm":
		h.mediaUploadConfirm(w, r, m)
	default:
		http.Error(w, "Unknown upload action.", http.StatusBadRequest)
	}
}

// PreviewVariantView is one size on the preview page.
type PreviewVariantView struct {
	Name     string
	Key      string
	Width    int
	Height   int
	Bytes    int
	BytesStr string
	Quality  int
	Format   string
	Reused   bool
	URL      string // /admin/media/preview/{token}/{name}
}

// MediaPreviewData drives admin/media_preview.html.
type MediaPreviewData struct {
	Model    *store.Model
	Token    string
	Colour   string
	Source   string
	Original PreviewVariantView
	Variants []PreviewVariantView // thumb, medium, large (in that order)
	Error    string
}

func (h *Handler) mediaUploadPreview(w http.ResponseWriter, r *http.Request, m *store.Model) {
	colour := strings.TrimSpace(r.FormValue("colour"))
	source := strings.TrimSpace(r.FormValue("source_url"))
	fail := func(msg string) { h.renderMediaModel(w, r, m, msg) }

	f, header, err := r.FormFile("image")
	if err != nil {
		fail("Choose an image file to upload (JPEG, PNG or WebP, max 10 MB).")
		return
	}
	defer f.Close()
	if header.Size > images.MaxUploadBytes {
		fail(fmt.Sprintf("That file is %s — the limit is 10 MB.", formatBytes(int(header.Size))))
		return
	}
	data, err := io.ReadAll(io.LimitReader(f, images.MaxUploadBytes+1))
	if err != nil {
		fail("Could not read the image file.")
		return
	}
	variants, _, _, err := images.ProcessUpload(data, header.Filename)
	if err != nil {
		fail("Could not process the image: " + err.Error())
		return
	}
	token, tokenID, err := newPreviewToken()
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	// Best effort: drop previews older than 15 minutes. This MUST run
	// BEFORE MkdirAll below: sweep deletes any dir whose meta.json cannot
	// be read, and a brand-new dir has no meta.json yet — sweeping after
	// creating it would delete the dir we are about to write into.
	sweepExpiredPreviews()
	dir := previewDir(tokenID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		h.serverError(w, r, err)
		return
	}
	meta := &previewMeta{
		ModelSlug: m.Slug,
		Colour:    colour,
		SourceURL: source,
		CreatedAt: time.Now(),
	}
	for _, name := range []string{"original", "thumb", "medium", "large"} {
		v, ok := variants[name]
		if !ok {
			continue // a size absent from the map was not generated
		}
		if err := os.WriteFile(filepath.Join(dir, name), v.Data, 0o600); err != nil {
			_ = os.RemoveAll(dir)
			h.serverError(w, r, err)
			return
		}
		meta.Variants = append(meta.Variants, previewVariant{
			Name: name, Key: v.Key, Width: v.Width, Height: v.Height,
			Bytes: len(v.Data), Quality: v.Quality, Format: v.Format,
			Reused: v.Reused, ContentType: v.ContentType(),
		})
	}
	if err := writePreviewMeta(dir, meta); err != nil {
		_ = os.RemoveAll(dir)
		h.serverError(w, r, err)
		return
	}
	view := func(v previewVariant) PreviewVariantView {
		return PreviewVariantView{
			Name: v.Name, Key: v.Key, Width: v.Width, Height: v.Height,
			Bytes: v.Bytes, BytesStr: formatBytes(v.Bytes), Quality: v.Quality,
			Format: v.Format, Reused: v.Reused,
			URL: "/admin/media/preview/" + token + "/" + v.Name,
		}
	}
	data2 := MediaPreviewData{Model: m, Token: token, Colour: colour, Source: source}
	for _, v := range meta.Variants {
		if v.Name == "original" {
			data2.Original = view(v)
			continue
		}
		data2.Variants = append(data2.Variants, view(v))
	}
	h.AdminRender(w, r, "media_preview", h.page(r,
		"Preview photo — "+m.Brand+" "+m.Name+" — Admin — ByteFlyo Shop",
		"Check the processed photo before saving it.", "/admin/media/"+m.Slug+"/upload", data2))
}

func (h *Handler) mediaUploadConfirm(w http.ResponseWriter, r *http.Request, m *store.Model) {
	token := r.FormValue("preview_token")
	tokenID, ok := validPreviewToken(token)
	if !ok {
		h.renderMediaModel(w, r, m, "That preview has expired or is invalid. Please upload the photo again.")
		return
	}
	meta, err := readPreviewMeta(tokenID)
	if err != nil {
		_ = os.RemoveAll(previewDir(tokenID))
		h.renderMediaModel(w, r, m, "That preview has expired. Please upload the photo again.")
		return
	}
	if meta.ModelSlug != m.Slug {
		http.Error(w, "Preview does not belong to this model.", http.StatusBadRequest)
		return
	}
	colour := strings.TrimSpace(r.FormValue("colour"))
	source := strings.TrimSpace(r.FormValue("source_url"))
	if colour == "" {
		colour = meta.Colour
	}
	if source == "" {
		source = meta.SourceURL
	}
	s := storage()
	if s == nil {
		h.renderMediaModel(w, r, m, "Image storage is not configured (set the R2 vars or STORAGE=local). The photo was not saved.")
		return
	}
	// Upload each DISTINCT payload once: reused variants share the
	// original key, so their bytes go up a single time.
	uploaded := map[string]bool{}
	var large previewVariant
	for _, name := range []string{"original", "thumb", "medium", "large"} {
		v, ok := meta.variant(name)
		if !ok {
			continue
		}
		if name == "large" {
			large = v
		}
		if uploaded[v.Key] {
			continue
		}
		b, err := os.ReadFile(filepath.Join(previewDir(tokenID), name))
		if err != nil {
			h.renderMediaModel(w, r, m, "The preview files are gone (expired?). Please upload the photo again.")
			return
		}
		if err := s.Put(r.Context(), v.Key, b, v.ContentType); err != nil {
			h.renderMediaModel(w, r, m, "Could not save the photo to storage: "+err.Error())
			return
		}
		uploaded[v.Key] = true
	}
	// One row per image; the key is the large variant's key (gallery.go).
	// First photo of a model becomes the primary automatically.
	existing, err := h.Store.ImagesForModel(m.ID)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	alt := imageAlt(m.Brand, m.Name, store.ProductImage{Colour: colour})
	if err := h.Store.AddImage(m.ID, large.Key, colour, alt, source,
		large.Width, large.Height, len(existing) == 0); err != nil {
		h.renderMediaModel(w, r, m, "Could not save the photo: "+err.Error())
		return
	}
	_ = os.RemoveAll(previewDir(tokenID))
	h.logActivity(r, "media_upload", m.Brand+" "+m.Name+": photo uploaded ("+large.Key+")")
	redirectToast(w, r, "/admin/media/"+m.Slug, "Photo saved for "+m.Brand+" "+m.Name)
}

// --- preview file serving ---------------------------------------------------

// MediaPreviewFile is GET /admin/media/preview/{token}/{size} — serves one
// processed variant of an unconfirmed upload so the preview page can
// show original vs processed. The token must verify and be unexpired;
// anything else is a 404 (no information leaked).
func (h *Handler) MediaPreviewFile(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		methodNotAllowed(w)
		return
	}
	token := r.PathValue("token")
	size := r.PathValue("size")
	tokenID, ok := validPreviewToken(token)
	if !ok {
		http.NotFound(w, r)
		return
	}
	meta, err := readPreviewMeta(tokenID)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	v, ok := meta.variant(size)
	if !ok {
		http.NotFound(w, r)
		return
	}
	b, err := os.ReadFile(filepath.Join(previewDir(tokenID), size))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", v.ContentType)
	w.Header().Set("Content-Length", strconv.Itoa(len(b)))
	w.Header().Set("Cache-Control", "private, max-age=900")
	_, _ = w.Write(b)
}
