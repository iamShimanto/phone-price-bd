// Package images is the image pipeline for ByteFlyo Shop.
//
// Storage: R2 (S3-compatible) in production, local disk for dev only.
// See NewFromEnv.
//
// Upload pipeline (ProcessUpload) — Sir's quality rules, applied here
// and nowhere else, so a re-encode can never compound loss:
//
//   - Accept JPEG / PNG / WebP only, max 10 MB.
//   - The ORIGINAL file is always kept as-is under "original/..." and
//     every size is generated from that original exactly once.
//   - Sizes (max width): thumb 320px (WebP q80), medium 800px (WebP q85),
//     large 1400px (WebP q88 — never q80, never aggressive).
//   - Resize is high-quality Lanczos3 (github.com/nfnt/resize), then a
//     light 3x3 sharpening convolution (centre 2.0, orthogonal
//     neighbours -0.25 — small amount, never over-sharpened) to restore
//     the crispness a downscale softens. Sharpening applies only to
//     downscaled variants, never to the original.
//   - NEVER upscale: a size is only downscaled when the original is
//     wider than that size. When the original already fits a target
//     size, that size's entry reuses the untouched original bytes
//     (Variant.Reused == true) — no re-encode, no invented pixels, no
//     duplicate copy in the database. In particular a WebP source that
//     already fits a size is NEVER re-encoded at lower quality.
//   - A downscale is always encoded once, straight from the decoded
//     original — never from an already-encoded variant.
//
// The returned map is keyed by size name ("original", "thumb", "medium",
// "large"). Each Variant carries its storage key, pixel dimensions,
// encoded bytes and quality, so the admin upload handler can render a
// before/after preview (original vs processed) before saving, and can
// record width/height per size in product_images. A size absent from the
// map was not generated (original too small — serve the original).
// A Variant with Reused == true holds the original bytes; the handler
// should store it once (under "original/...") and point that size at
// the original key rather than uploading the same bytes twice.
package images

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif"  // decode sniffing only — GIF uploads are rejected
	_ "image/jpeg" // decode support
	_ "image/png"  // decode support
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/chai2010/webp"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/nfnt/resize"
)

// MaxUploadBytes is the largest accepted upload: 10 MB.
const MaxUploadBytes = 10 << 20

// Storage is the object store behind phone images. Implementations:
// R2Storage (production) and LocalStorage (dev only).
type Storage interface {
	// Put stores data under key with the given MIME content type.
	Put(ctx context.Context, key string, data []byte, contentType string) error
	// Delete removes the object at key. Deleting a missing key is not an error.
	Delete(ctx context.Context, key string) error
	// URL returns the public URL for key.
	URL(key string) string
}

// ---------------------------------------------------------------------------
// R2 (production)
// ---------------------------------------------------------------------------

// R2Storage stores objects in a Cloudflare R2 bucket via the S3 API.
type R2Storage struct {
	client    *minio.Client
	bucket    string
	publicURL string
}

// NewR2Storage builds an R2 client. accountID is the Cloudflare account
// ID; the S3 endpoint is https://<accountID>.r2.cloudflarestorage.com.
// No network call is made here; the first Put/Delete talks to R2.
func NewR2Storage(accountID, bucket, publicURL, accessKey, secretKey string) (*R2Storage, error) {
	client, err := minio.New(accountID+".r2.cloudflarestorage.com", &minio.Options{
		Creds:  credentials.NewStaticV4(accessKey, secretKey, ""),
		Secure: true,
	})
	if err != nil {
		return nil, fmt.Errorf("r2 client: %w", err)
	}
	return &R2Storage{client: client, bucket: bucket, publicURL: strings.TrimSuffix(publicURL, "/")}, nil
}

func (r *R2Storage) Put(ctx context.Context, key string, data []byte, contentType string) error {
	_, err := r.client.PutObject(ctx, r.bucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: contentType})
	if err != nil {
		return fmt.Errorf("r2 put %s: %w", key, err)
	}
	return nil
}

func (r *R2Storage) Delete(ctx context.Context, key string) error {
	if err := r.client.RemoveObject(ctx, r.bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("r2 delete %s: %w", key, err)
	}
	return nil
}

func (r *R2Storage) URL(key string) string { return r.publicURL + "/" + key }

// ---------------------------------------------------------------------------
// Local disk (DEV ONLY)
// ---------------------------------------------------------------------------

// LocalStorage stores objects under dir/<key> on local disk and serves
// them at /static/uploads/<key>.
//
// DEV ONLY local image storage — production uses R2. Never point this at
// production: uploads would live on one machine's disk, outside any
// backup, and would vanish on a redeploy.
type LocalStorage struct{ dir string }

// NewLocalStorage returns a dev-only local store rooted at dir
// (e.g. "web/static/uploads"). It logs the DEV ONLY warning on creation.
func NewLocalStorage(dir string) *LocalStorage {
	log.Print("DEV ONLY local image storage — production uses R2")
	return &LocalStorage{dir: dir}
}

func (l *LocalStorage) localPath(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("empty image key")
	}
	absDir, err := filepath.Abs(l.dir)
	if err != nil {
		return "", err
	}
	p := filepath.Join(absDir, filepath.FromSlash(key))
	if p != absDir && !strings.HasPrefix(p, absDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("invalid image key %q: escapes the uploads dir", key)
	}
	return p, nil
}

func (l *LocalStorage) Put(ctx context.Context, key string, data []byte, contentType string) error {
	p, err := l.localPath(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("local put %s: %w", key, err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		return fmt.Errorf("local put %s: %w", key, err)
	}
	return nil
}

func (l *LocalStorage) Delete(ctx context.Context, key string) error {
	p, err := l.localPath(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("local delete %s: %w", key, err)
	}
	return nil
}

func (l *LocalStorage) URL(key string) string { return "/static/uploads/" + key }

// ---------------------------------------------------------------------------
// Config
// ---------------------------------------------------------------------------

// NewFromEnv picks the storage backend from the environment:
//
//   - R2Storage when all five R2 vars are set: R2_ACCOUNT_ID,
//     R2_BUCKET, R2_PUBLIC_URL, R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY.
//   - LocalStorage (dev only) when STORAGE=local.
//   - Otherwise an error naming the missing R2 vars — live R2 upload
//     needs Sir's real R2 keys, which must never be invented.
//
// When all five R2 vars are set, R2 wins and STORAGE is ignored.
func NewFromEnv() (Storage, error) {
	vars := map[string]string{
		"R2_ACCOUNT_ID":        os.Getenv("R2_ACCOUNT_ID"),
		"R2_BUCKET":            os.Getenv("R2_BUCKET"),
		"R2_PUBLIC_URL":        os.Getenv("R2_PUBLIC_URL"),
		"R2_ACCESS_KEY_ID":     os.Getenv("R2_ACCESS_KEY_ID"),
		"R2_SECRET_ACCESS_KEY": os.Getenv("R2_SECRET_ACCESS_KEY"),
	}
	var missing []string
	for _, name := range []string{"R2_ACCOUNT_ID", "R2_BUCKET", "R2_PUBLIC_URL", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY"} {
		if vars[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) == 0 {
		return NewR2Storage(vars["R2_ACCOUNT_ID"], vars["R2_BUCKET"], vars["R2_PUBLIC_URL"],
			vars["R2_ACCESS_KEY_ID"], vars["R2_SECRET_ACCESS_KEY"])
	}
	if os.Getenv("STORAGE") == "local" {
		dir := os.Getenv("LOCAL_UPLOADS_DIR")
		if dir == "" {
			dir = "web/static/uploads"
		}
		return NewLocalStorage(dir), nil
	}
	return nil, fmt.Errorf("image storage not configured: missing %s; set all 5 R2_* vars or STORAGE=local (dev only)",
		strings.Join(missing, ", "))
}

// ---------------------------------------------------------------------------
// Upload processing
// ---------------------------------------------------------------------------

// Variant is one processed size of an upload. Key is the storage key
// (e.g. "large/samsung-galaxy-a56-5g.webp"). Width/Height are pixel
// dimensions; Quality is the encode quality (0 when the bytes are the
// untouched source, i.e. Reused). Format is "webp", "jpeg" or "png".
// Reused means Data is the original upload bytes, byte-identical — the
// original already fit that size, so no re-encode and no upscale happened.
type Variant struct {
	Key     string
	Data    []byte
	Width   int
	Height  int
	Quality int
	Format  string
	Reused  bool
}

// targetSize is one generated size: max width in px + WebP quality.
type targetSize struct {
	name     string
	maxWidth int
	quality  int
}

var targetSizes = []targetSize{
	{"thumb", 320, 80},  // q80 is acceptable only for the thumb
	{"medium", 800, 85}, // q85
	{"large", 1400, 88}, // q88 — large is never q80
}

// ProcessUpload validates an upload and produces the size variants.
//
//   - data must be JPEG, PNG or WebP and at most MaxUploadBytes (10 MB).
//   - Returns a map keyed by size name ("original", "thumb", "medium",
//     "large"), plus the original pixel width and height.
//   - "original" always holds the upload bytes as-is.
//   - A size is downscaled (Lanczos3 + light sharpen, WebP at the
//     quality above) only when the original is wider than that size.
//     Otherwise the size entry reuses the original bytes (Reused=true).
//
// The filename is used only to derive the storage base name; the file
// extension comes from the detected image format, never the filename.
func ProcessUpload(data []byte, filename string) (variants map[string]Variant, width, height int, err error) {
	if len(data) == 0 {
		return nil, 0, 0, fmt.Errorf("empty upload")
	}
	if len(data) > MaxUploadBytes {
		return nil, 0, 0, fmt.Errorf("upload is %d bytes, over the %d byte (10 MB) limit", len(data), MaxUploadBytes)
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("not a readable image: %w", err)
	}
	var ext string
	switch format {
	case "jpeg":
		ext = "jpg"
	case "png":
		ext = "png"
	case "webp":
		ext = "webp"
	default:
		return nil, 0, 0, fmt.Errorf("unsupported image format %q: only jpeg, png and webp are accepted", format)
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, 0, 0, fmt.Errorf("could not decode %s image: %w", format, err)
	}
	width, height = cfg.Width, cfg.Height
	base := slugify(strings.TrimSuffix(filepath.Base(filename), filepath.Ext(filename)))

	variants = map[string]Variant{
		"original": {
			Key:    "original/" + base + "." + ext,
			Data:   data,
			Width:  width,
			Height: height,
			Format: ext,
			Reused: true, // the original is, by definition, untouched
		},
	}
	for _, ts := range targetSizes {
		key := ts.name + "/" + base + ".webp"
		if width <= ts.maxWidth {
			// Already fits: no upscale, no re-encode — serve the
			// original bytes for this size (see package doc).
			variants[ts.name] = Variant{
				Key:    "original/" + base + "." + ext,
				Data:   data,
				Width:  width,
				Height: height,
				Format: ext,
				Reused: true,
			}
			continue
		}
		scaled := resize.Resize(uint(ts.maxWidth), 0, src, resize.Lanczos3)
		sharp := sharpen(scaled)
		var buf bytes.Buffer
		if err := webp.Encode(&buf, sharp, &webp.Options{Lossless: false, Quality: float32(ts.quality)}); err != nil {
			return nil, 0, 0, fmt.Errorf("webp encode %s: %w", ts.name, err)
		}
		b := sharp.Bounds()
		variants[ts.name] = Variant{
			Key:     key,
			Data:    buf.Bytes(),
			Width:   b.Dx(),
			Height:  b.Dy(),
			Quality: ts.quality,
			Format:  "webp",
		}
	}
	return variants, width, height, nil
}

// ContentType returns the MIME type for a Variant's format.
func (v Variant) ContentType() string {
	switch v.Format {
	case "webp":
		return "image/webp"
	case "png":
		return "image/png"
	default:
		return "image/jpeg"
	}
}

// DetectContentType sniffs the MIME type of raw bytes (helper for handlers
// storing the original).
func DetectContentType(data []byte) string { return http.DetectContentType(data) }

// sharpen applies a light 3x3 sharpening convolution to img: centre 2.0,
// orthogonal neighbours -0.25, corners 0 (kernel sums to 1.0, so overall
// brightness is unchanged). Small amount on purpose — it restores the
// crispness lost in the downscale without halos or over-sharpening.
// Alpha is copied through untouched; only RGB is convolved.
func sharpen(img image.Image) *image.RGBA {
	b := img.Bounds()
	src := image.NewRGBA(b)
	draw.Draw(src, b, img, b.Min, draw.Src)
	out := image.NewRGBA(b)
	at := func(x, y int) (r, g, bl float64) {
		if x < b.Min.X {
			x = b.Min.X
		}
		if x >= b.Max.X {
			x = b.Max.X - 1
		}
		if y < b.Min.Y {
			y = b.Min.Y
		}
		if y >= b.Max.Y {
			y = b.Max.Y - 1
		}
		c := src.RGBAAt(x, y)
		return float64(c.R), float64(c.G), float64(c.B)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			cr, cg, cb := at(x, y)
			lr, lg, lb := at(x-1, y)
			rr, rg, rb := at(x+1, y)
			ur, ug, ub := at(x, y-1)
			dr, dg, db := at(x, y+1)
			out.SetRGBA(x, y, color.RGBA{
				R: uint8(clamp(2.0*cr - 0.25*(lr+rr+ur+dr))),
				G: uint8(clamp(2.0*cg - 0.25*(lg+rg+ug+dg))),
				B: uint8(clamp(2.0*cb - 0.25*(lb+rb+ub+db))),
				A: src.RGBAAt(x, y).A,
			})
		}
	}
	return out
}

func clamp(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return v
}

// slugify turns a filename stem into a safe storage base name.
func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z' || r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash && b.Len() > 0 {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "image"
	}
	return out
}
