// Gallery helpers for the public model page.
//
// KEY CONVENTION (one row per image): product_images holds ONE row per
// uploaded image, and its image_key is the LARGE variant's key
// ("large/<base>.webp" when the original was wider than 1400px, otherwise
// the original key "original/<base>.<ext>" — see images.ProcessUpload,
// where a size that already fits reuses the untouched original bytes).
// The other sizes are derived from that one key by swapping the size
// prefix, never by another DB row and never by guessing a filename:
//
//	large/<base>.webp  -> thumb/<base>.webp, medium/<base>.webp
//	original/<base>.*  -> every size IS the original (nothing was
//	                       downscaled, so there is nothing else to serve)
//
// This is safe because a "large/..." key only exists when the original
// was wider than 1400px, which implies it was also wider than the 800px
// and 320px targets, so thumb and medium were genuinely generated.
// A key with any other prefix is served as-is for every size (defensive
// fallback for rows written before this convention).
//
// No photo is ever invented here: a model with no image rows renders a
// "No photos yet" placeholder, never another model's photo and never a
// generated image.
package handlers

import (
	"log/slog"
	"strings"
	"sync"

	"phonepricebd/internal/images"
	"phonepricebd/internal/store"
)

// imageStorage is the object store behind gallery URLs, set by
// SetImageStorage (called from main wiring). It is package-level so the
// template funcs (registered in init below) can resolve URLs.
var (
	imageStorageMu sync.Mutex
	imageStorage   images.Storage
	storageOnce    sync.Once
)

// SetImageStorage sets the storage used for gallery image URLs. When s
// is nil it falls back to images.NewFromEnv() (R2 when all five R2 vars
// are set, LocalStorage when STORAGE=local); when that also fails the
// storage stays unset and the URL helpers return "" — the gallery then
// renders the placeholder instead of a broken image.
func SetImageStorage(s images.Storage) {
	imageStorageMu.Lock()
	defer imageStorageMu.Unlock()
	if s == nil {
		if env, err := images.NewFromEnv(); err == nil {
			s = env
		} else {
			slog.Warn("gallery image storage not configured", "err", err)
		}
	}
	imageStorage = s
}

// storage returns the configured storage, lazily defaulting via
// NewFromEnv() once when SetImageStorage was never called (e.g. tests or
// a wiring miss). Nil when nothing is configured.
func storage() images.Storage {
	storageOnce.Do(func() {
		imageStorageMu.Lock()
		defer imageStorageMu.Unlock()
		if imageStorage == nil {
			if env, err := images.NewFromEnv(); err == nil {
				imageStorage = env
			}
		}
	})
	imageStorageMu.Lock()
	defer imageStorageMu.Unlock()
	return imageStorage
}

// sizedKey derives the storage key for size ("thumb", "medium", "large")
// from a stored image key, per the convention in the package doc.
func sizedKey(key, size string) string {
	if strings.HasPrefix(key, "large/") {
		return size + "/" + strings.TrimPrefix(key, "large/")
	}
	return key
}

// ImageURLs returns the public URLs for the thumb, medium and large sizes
// of one stored image. A size that was never generated falls back to the
// stored key itself (see package doc). "" when no storage is configured.
func ImageURLs(img store.ProductImage) map[string]string {
	s := storage()
	if s == nil || img.Key == "" {
		return map[string]string{"thumb": "", "medium": "", "large": ""}
	}
	return map[string]string{
		"thumb":  s.URL(sizedKey(img.Key, "thumb")),
		"medium": s.URL(sizedKey(img.Key, "medium")),
		"large":  s.URL(sizedKey(img.Key, "large")),
	}
}

// imageURL returns the public URL for an image's large size — the main
// display size on the model page and in admin. "" when unconfigured.
func imageURL(img store.ProductImage) string { return ImageURLs(img)["large"] }

// imageAlt builds the alt text for a gallery image: brand + model +
// colour. Never an invented description of the photo's contents.
func imageAlt(brand, name string, img store.ProductImage) string {
	alt := strings.TrimSpace(brand + " " + name)
	if c := strings.TrimSpace(img.Colour); c != "" {
		alt += " — " + c
	}
	return alt
}

// imgWidth / imgHeight return the stored large-variant dimensions (0
// when unknown) for width/height attributes (no CLS).
func imgWidth(img store.ProductImage) int {
	if img.Width == nil {
		return 0
	}
	return *img.Width
}

func imgHeight(img store.ProductImage) int {
	if img.Height == nil {
		return 0
	}
	return *img.Height
}

// imgThumbHeight returns the thumb height (320px wide) scaled from the
// stored large dimensions, so thumbnail <img> tags also carry exact
// width/height attributes. 0 when the dimensions are unknown.
func imgThumbHeight(img store.ProductImage) int {
	w, h := imgWidth(img), imgHeight(img)
	if w <= 0 || h <= 0 {
		return 0
	}
	return h * 320 / w
}

// primaryImage returns the model's primary image (IsPrimary), or the
// first image when none is flagged primary. Zero value when no images.
func primaryImage(imgs []store.ProductImage) store.ProductImage {
	for _, img := range imgs {
		if img.IsPrimary {
			return img
		}
	}
	if len(imgs) > 0 {
		return imgs[0]
	}
	return store.ProductImage{}
}

// primaryIndex returns the index of the model's primary image in imgs,
// or 0 when none is flagged primary.
func primaryIndex(imgs []store.ProductImage) int {
	for i, img := range imgs {
		if img.IsPrimary {
			return i
		}
	}
	return 0
}

func init() {
	// Public templates (render.go funcMap) and admin templates
	// (admin_render.go adminFuncMap) share the gallery helpers. init()
	// runs before any template is parsed, so registration here is safe.
	funcMap["imageURL"] = imageURL
	funcMap["imageURLs"] = ImageURLs
	funcMap["imageAlt"] = imageAlt
	funcMap["imgWidth"] = imgWidth
	funcMap["imgHeight"] = imgHeight
	funcMap["imgThumbHeight"] = imgThumbHeight
	funcMap["primaryImage"] = primaryImage
	funcMap["primaryIndex"] = primaryIndex

	adminFuncMap["imageURL"] = imageURL
	adminFuncMap["imageURLs"] = ImageURLs
	adminFuncMap["imageAlt"] = imageAlt
	adminFuncMap["imgWidth"] = imgWidth
	adminFuncMap["imgHeight"] = imgHeight
	adminFuncMap["imgThumbHeight"] = imgThumbHeight
}
