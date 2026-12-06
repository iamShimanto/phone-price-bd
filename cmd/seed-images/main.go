// Command seed-images seeds OFFICIAL brand product photos for ByteFlyo Shop.
//
// Usage (from the repo root):
//
//	STORAGE=local go run ./cmd/seed-images [--manifest cmd/seed-images/manifest.json] [--force] [--dry-run]
//
// The manifest (JSON) lists, per model slug, the official source URLs to
// download — brand official pages / press kits only, never competitor
// CDNs, never AI-generated photos. Each URL is downloaded ONCE into
// cmd/seed-images/downloads (cached there, so a re-run does not
// re-download), processed through images.ProcessUpload exactly like the
// admin upload flow, stored via images.NewFromEnv() (STORAGE=local for
// dev; R2 when the five R2_* vars are set), and recorded with
// store.AddImage (one row per image, key = the large variant's key,
// first image of a model becomes primary, alt = "Brand Model — Colour").
//
// Re-runnable: models that already have images are skipped unless
// --force is given, in which case their existing rows (and stored
// objects, best effort) are removed first and the model is re-seeded.
package main

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "github.com/lib/pq"
	"phonepricebd/internal/images"
	"phonepricebd/internal/store"
)

// imageSpec is one official photo for a model.
type imageSpec struct {
	SourceURL string `json:"source_url"`         // official brand image URL (downloaded once)
	PageURL   string `json:"page_url"`           // official product page the image came from
	Colour    string `json:"colour,omitempty"`   // e.g. "Awesome Graphite"
	Angle     string `json:"angle"`              // front | back | side | angle | colour | hero
	Alt       string `json:"alt,omitempty"`      // optional override; default "Brand Model — Colour"
	Filename  string `json:"filename,omitempty"` // optional storage stem override
}

// modelSpec is one model to seed.
type modelSpec struct {
	Slug   string      `json:"slug"`
	Images []imageSpec `json:"images"`
}

type manifest struct {
	Models []modelSpec `json:"models"`
}

const userAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/126.0 Safari/537.36"

func slugify(s string) string { return store.Slugify(s) }

func main() {
	log.SetFlags(log.LstdFlags | log.Lshortfile)
	dsn := flag.String("dsn", os.Getenv("DATABASE_URL"), "postgres DSN")
	manifestPath := flag.String("manifest", "cmd/seed-images/manifest.json", "manifest JSON path")
	downloadDir := flag.String("downloads", "cmd/seed-images/downloads", "directory caching downloaded originals")
	force := flag.Bool("force", false, "re-seed models that already have images (removes their existing rows first)")
	dryRun := flag.Bool("dry-run", false, "download + process only; do not write storage or DB rows")
	flag.Parse()
	if *dsn == "" {
		*dsn = "postgres://phonepricebd:phonepricebd@localhost:5432/phonepricebd?sslmode=disable"
	}

	raw, err := os.ReadFile(*manifestPath)
	if err != nil {
		log.Fatalf("read manifest: %v", err)
	}
	var mf manifest
	if err := json.Unmarshal(raw, &mf); err != nil {
		log.Fatalf("parse manifest: %v", err)
	}
	if err := os.MkdirAll(*downloadDir, 0o755); err != nil {
		log.Fatalf("mkdir downloads: %v", err)
	}

	st, err := store.Open(*dsn)
	if err != nil {
		log.Fatalf("open store: %v", err)
	}
	defer st.DB.Close()

	var storage images.Storage
	if !*dryRun {
		storage, err = images.NewFromEnv()
		if err != nil {
			log.Fatalf("image storage: %v", err)
		}
	}

	ctx := context.Background()
	client := &http.Client{Timeout: 60 * time.Second}
	seeded, skipped, failed := 0, 0, 0
	for _, ms := range mf.Models {
		m, err := st.ModelBySlug(ms.Slug)
		if err != nil {
			log.Printf("SKIP %s: model not in DB (%v)", ms.Slug, err)
			failed++
			continue
		}
		existing, err := st.ImagesForModel(m.ID)
		if err != nil {
			log.Printf("FAIL %s: list images: %v", ms.Slug, err)
			failed++
			continue
		}
		if len(existing) > 0 && !*force {
			log.Printf("SKIP %s: already has %d image(s) (use --force to re-seed)", ms.Slug, len(existing))
			skipped++
			continue
		}
		if len(existing) > 0 && *force && !*dryRun {
			if err := removeExisting(ctx, st, storage, m.ID, existing); err != nil {
				log.Printf("FAIL %s: remove existing: %v", ms.Slug, err)
				failed++
				continue
			}
			existing = nil
		}
		n := 0
		for i, spec := range ms.Images {
			if err := seedOne(ctx, client, st, storage, *downloadDir, m, spec, i, len(existing) == 0 && n == 0, *dryRun); err != nil {
				log.Printf("FAIL %s [%s]: %v", ms.Slug, spec.SourceURL, err)
				failed++
				continue
			}
			n++
		}
		log.Printf("OK %s (%s): %d/%d image(s) seeded", m.Brand+" "+m.Name, ms.Slug, n, len(ms.Images))
		seeded += n
	}
	with, with2, zero, err := st.ImageCounts()
	if err != nil {
		log.Fatalf("image counts: %v", err)
	}
	fmt.Printf("\nSUMMARY: %d image(s) seeded this run, %d model(s) skipped (already have images), %d failure(s)\n", seeded, skipped, failed)
	fmt.Printf("DB TOTALS: models with >=1 image: %d, with >=2: %d, with 0: %d\n", with, with2, zero)
}

// removeExisting deletes a model's current image rows and their stored
// objects (large key + the thumb/medium keys derived from it; when the
// large key IS the original key there is only one object).
func removeExisting(ctx context.Context, st *store.Store, storage images.Storage, modelID int, existing []store.ProductImage) error {
	for _, img := range existing {
		key, err := st.DeleteImage(img.ID)
		if err != nil {
			return err
		}
		if storage == nil {
			continue
		}
		_ = storage.Delete(ctx, key)
		if strings.HasPrefix(key, "large/") {
			base := strings.TrimPrefix(key, "large/")
			_ = storage.Delete(ctx, "thumb/"+base)
			_ = storage.Delete(ctx, "medium/"+base)
		}
	}
	return nil
}

// seedOne downloads (once, cached), processes and stores a single image.
func seedOne(ctx context.Context, client *http.Client, st *store.Store, storage images.Storage, downloadDir string, m *store.Model, spec imageSpec, idx int, primary, dryRun bool) error {
	if spec.SourceURL == "" {
		return fmt.Errorf("empty source_url")
	}
	stem := spec.Filename
	if stem == "" {
		stem = m.Slug
		if spec.Angle != "" {
			stem += "-" + slugify(spec.Angle)
		}
		if spec.Colour != "" {
			stem += "-" + slugify(spec.Colour)
		}
		if idx > 0 {
			// keep the stem stable for the first image of an angle/colour;
			// only disambiguate repeats
			stem += fmt.Sprintf("-%d", idx+1)
		}
	}
	// Cache key: sha1 of the source URL, so a re-run never re-downloads.
	sum := sha1.Sum([]byte(spec.SourceURL))
	cached := filepath.Join(downloadDir, hex.EncodeToString(sum[:])+".bin")
	data, err := os.ReadFile(cached)
	if err != nil {
		data, err = download(client, spec.SourceURL)
		if err != nil {
			return err
		}
		if err := os.WriteFile(cached, data, 0o644); err != nil {
			return fmt.Errorf("cache download: %w", err)
		}
	}
	// ProcessUpload needs a filename only for the storage base name; the
	// extension comes from the detected format, never the filename.
	variants, _, _, err := images.ProcessUpload(data, stem+".jpg")
	if err != nil {
		return fmt.Errorf("process upload: %w", err)
	}
	large, ok := variants["large"]
	if !ok {
		return fmt.Errorf("no large variant produced")
	}
	alt := spec.Alt
	if alt == "" {
		alt = strings.TrimSpace(m.Brand + " " + m.Name)
		if spec.Colour != "" {
			alt += " — " + spec.Colour
		}
	}
	if dryRun {
		log.Printf("DRY-RUN %s: %s -> %s (%dx%d, source %s)", m.Slug, stem, large.Key, large.Width, large.Height, spec.SourceURL)
		return nil
	}
	// Upload each DISTINCT payload once (reused variants share the
	// original key) — same order as the admin confirm flow.
	uploaded := map[string]bool{}
	for _, name := range []string{"original", "thumb", "medium", "large"} {
		v, ok := variants[name]
		if !ok || uploaded[v.Key] {
			continue
		}
		if err := storage.Put(ctx, v.Key, v.Data, v.ContentType()); err != nil {
			return fmt.Errorf("storage put %s: %w", v.Key, err)
		}
		uploaded[v.Key] = true
	}
	if err := st.AddImage(m.ID, large.Key, spec.Colour, alt, spec.SourceURL, large.Width, large.Height, primary); err != nil {
		return fmt.Errorf("add image row: %w", err)
	}
	log.Printf("SEEDED %s: %s (%dx%d) colour=%q angle=%q source=%s", m.Slug, large.Key, large.Width, large.Height, spec.Colour, spec.Angle, spec.SourceURL)
	return nil
}

// download fetches one image with a browser UA. No retries beyond the
// client's timeout: a dead official URL is a missing image, not a
// reason to guess another one.
func download(client *http.Client, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	// NOTE: do NOT list image/avif here. Several brand CDNs (Samsung,
	// Motorola, Huawei) negotiate AVIF when it is offered, and
	// images.ProcessUpload rejects AVIF. WebP/JPEG/PNG only.
	req.Header.Set("Accept", "image/webp,image/png,image/jpeg,*/*;q=0.8")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("GET %s: %w", url, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, images.MaxUploadBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", url, err)
	}
	if len(data) > images.MaxUploadBytes {
		return nil, fmt.Errorf("%s: %d bytes, over the 10 MB limit", url, len(data))
	}
	return data, nil
}
