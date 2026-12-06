package images_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"

	"github.com/chai2010/webp"

	"phonepricebd/internal/images"
)

// makePhoto builds a deterministic photo-like image (gradient + shapes +
// noise) so encoded sizes are realistic instead of flat-colour trivial.
func makePhoto(w, h int) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			r := uint8(40 + (x*180)/w)
			g := uint8(60 + (y*140)/h)
			b := uint8(200 - (x*120)/w)
			// deterministic "noise" so the encoder has real detail to keep
			n := uint8((x*7 + y*13) % 23)
			img.SetRGBA(x, y, color.RGBA{r + n, g + n/2, b + n, 255})
		}
	}
	// a few solid shapes (phone-body-like blocks)
	for y := h / 4; y < 3*h/4; y++ {
		for x := w / 3; x < 2*w/3; x++ {
			img.SetRGBA(x, y, color.RGBA{20, 20, 24, 255})
		}
	}
	return img
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 92}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func encodeWebP(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := webp.Encode(&buf, img, &webp.Options{Quality: 90}); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestProcessUploadRejectsNonImage(t *testing.T) {
	if _, _, _, err := images.ProcessUpload([]byte("this is not an image at all"), "x.jpg"); err == nil {
		t.Error("expected error for non-image data, got nil")
	}
	if _, _, _, err := images.ProcessUpload(nil, "x.jpg"); err == nil {
		t.Error("expected error for empty upload, got nil")
	}
}

func TestProcessUploadRejectsOversize(t *testing.T) {
	big := make([]byte, images.MaxUploadBytes+1)
	if _, _, _, err := images.ProcessUpload(big, "big.jpg"); err == nil {
		t.Error("expected error for >10MB upload, got nil")
	}
}

func TestProcessUploadSizes(t *testing.T) {
	src := encodeJPEG(t, makePhoto(1000, 600))
	variants, w, h, err := images.ProcessUpload(src, "Samsung Galaxy A56 5G.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if w != 1000 || h != 600 {
		t.Fatalf("original dims = %dx%d, want 1000x600", w, h)
	}
	orig := variants["original"]
	if orig.Key != "original/samsung-galaxy-a56-5g.jpg" {
		t.Errorf("original key = %q", orig.Key)
	}
	if !bytes.Equal(orig.Data, src) {
		t.Error("original variant must hold the upload bytes as-is")
	}
	thumb := variants["thumb"]
	if thumb.Width != 320 || thumb.Height != 192 {
		t.Errorf("thumb = %dx%d, want 320x192", thumb.Width, thumb.Height)
	}
	if thumb.Format != "webp" || thumb.Quality != 80 || thumb.Reused {
		t.Errorf("thumb = format %q q%d reused=%v, want webp q80 reused=false", thumb.Format, thumb.Quality, thumb.Reused)
	}
	medium := variants["medium"]
	if medium.Width != 800 || medium.Height != 480 {
		t.Errorf("medium = %dx%d, want 800x480", medium.Width, medium.Height)
	}
	if medium.Format != "webp" || medium.Quality != 85 || medium.Reused {
		t.Errorf("medium = format %q q%d reused=%v, want webp q85 reused=false", medium.Format, medium.Quality, medium.Reused)
	}
	// 1000px original already fits the 1400px large size: no upscale,
	// no re-encode — the large entry reuses the original bytes.
	large := variants["large"]
	if !large.Reused || !bytes.Equal(large.Data, src) {
		t.Error("large must reuse the original bytes when the source already fits")
	}
	if large.Width != 1000 || large.Height != 600 {
		t.Errorf("large = %dx%d, want native 1000x600", large.Width, large.Height)
	}
	if large.Key != orig.Key {
		t.Errorf("reused large key = %q, want original key %q", large.Key, orig.Key)
	}
}

func TestProcessUploadWebPFitting(t *testing.T) {
	// WebP source, 500px wide: thumb is downscaled + re-encoded once,
	// medium and large already fit and must keep the source bytes.
	src := encodeWebP(t, makePhoto(500, 300))
	variants, _, _, err := images.ProcessUpload(src, "phone.webp")
	if err != nil {
		t.Fatal(err)
	}
	if thumb := variants["thumb"]; thumb.Reused || thumb.Format != "webp" || thumb.Width != 320 {
		t.Errorf("thumb = reused=%v format=%q width=%d, want downscaled webp 320", thumb.Reused, thumb.Format, thumb.Width)
	}
	for _, name := range []string{"medium", "large"} {
		v := variants[name]
		if !v.Reused || !bytes.Equal(v.Data, src) {
			t.Errorf("%s must reuse the untouched WebP source bytes", name)
		}
		if v.Format != "webp" {
			t.Errorf("%s format = %q, want webp", name, v.Format)
		}
	}
}

func TestProcessUploadNeverUpscales(t *testing.T) {
	src := encodeJPEG(t, makePhoto(200, 100))
	variants, w, h, err := images.ProcessUpload(src, "tiny.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if w != 200 || h != 100 {
		t.Fatalf("dims = %dx%d, want 200x100", w, h)
	}
	for _, name := range []string{"thumb", "medium", "large"} {
		v := variants[name]
		if !v.Reused || v.Width != 200 || v.Height != 100 {
			t.Errorf("%s = reused=%v %dx%d, want reused original 200x100", name, v.Reused, v.Width, v.Height)
		}
	}
}

func TestProcessUploadRejectsGIF(t *testing.T) {
	// GIF decodes fine in stdlib but is not an accepted upload format.
	var buf bytes.Buffer
	// minimal 1x1 GIF header + body is enough for DecodeConfig to sniff it
	buf.WriteString("GIF89a")
	buf.Write([]byte{1, 0, 1, 0, 0x80, 0, 0, 0, 0, 0, 0, 0, 0, 0x2c, 0, 0, 0, 0, 1, 0, 1, 0, 0, 2, 2, 0x44, 1, 0, 0x3b})
	if _, _, _, err := images.ProcessUpload(buf.Bytes(), "anim.gif"); err == nil {
		t.Error("expected error for GIF upload, got nil")
	}
}

func TestLocalStorageRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st := images.NewLocalStorage(dir)
	ctx := context.Background()
	key := "large/test-phone.webp"
	data := []byte("fake-webp-bytes")
	if err := st.Put(ctx, key, data, "image/webp"); err != nil {
		t.Fatal(err)
	}
	if got := st.URL(key); got != "/static/uploads/"+key {
		t.Errorf("URL = %q", got)
	}
	got, err := os.ReadFile(filepath.Join(dir, key))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, data) {
		t.Error("stored bytes differ from uploaded bytes")
	}
	if err := st.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, key)); !os.IsNotExist(err) {
		t.Error("file still exists after Delete")
	}
	// Deleting a missing key is not an error.
	if err := st.Delete(ctx, key); err != nil {
		t.Errorf("Delete of missing key = %v, want nil", err)
	}
	// Keys must not escape the root dir.
	if err := st.Put(ctx, "../escape.txt", data, "text/plain"); err == nil {
		t.Error("expected error for key escaping the uploads dir")
	}
}

func clearR2Env(t *testing.T) {
	t.Helper()
	for _, k := range []string{"R2_ACCOUNT_ID", "R2_BUCKET", "R2_PUBLIC_URL", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "STORAGE", "LOCAL_UPLOADS_DIR"} {
		t.Setenv(k, "")
	}
}

func TestNewFromEnvErrorsWhenKeysMissing(t *testing.T) {
	clearR2Env(t)
	if _, err := images.NewFromEnv(); err == nil {
		t.Error("expected error with no R2 vars and no STORAGE=local, got nil")
	} else if !bytes.Contains([]byte(err.Error()), []byte("R2_ACCOUNT_ID")) {
		t.Errorf("error should name the missing vars, got: %v", err)
	}
	// Partial R2 vars are still an error (no invented keys, no guessing).
	t.Setenv("R2_ACCOUNT_ID", "abc123")
	t.Setenv("R2_BUCKET", "phones")
	if _, err := images.NewFromEnv(); err == nil {
		t.Error("expected error with only some R2 vars set, got nil")
	}
}

func TestNewFromEnvLocal(t *testing.T) {
	clearR2Env(t)
	t.Setenv("STORAGE", "local")
	st, err := images.NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.URL("thumb/x.webp"); got != "/static/uploads/thumb/x.webp" {
		t.Errorf("local URL = %q", got)
	}
}

func TestNewFromEnvR2(t *testing.T) {
	// Config-only check: no network call is made.
	clearR2Env(t)
	t.Setenv("R2_ACCOUNT_ID", "testaccount")
	t.Setenv("R2_BUCKET", "phone-images")
	t.Setenv("R2_PUBLIC_URL", "https://img.example.com")
	t.Setenv("R2_ACCESS_KEY_ID", "dummy-key-id")
	t.Setenv("R2_SECRET_ACCESS_KEY", "dummy-secret")
	st, err := images.NewFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	if got := st.URL("large/phone.webp"); got != "https://img.example.com/large/phone.webp" {
		t.Errorf("R2 URL = %q", got)
	}
}

// TestProcessUploadRealPhoto verifies the pipeline against a real photo.
// Set PHONE_SAMPLE_IMAGE to a JPEG/PNG/WebP file and SAMPLE_OUT_DIR to a
// directory to keep the processed variants; otherwise the test skips.
// Run: PHONE_SAMPLE_IMAGE=/tmp/phone-sample.jpg SAMPLE_OUT_DIR=/tmp/img-out go test ./internal/images/ -run TestProcessUploadRealPhoto -v
func TestProcessUploadRealPhoto(t *testing.T) {
	srcPath := os.Getenv("PHONE_SAMPLE_IMAGE")
	if srcPath == "" {
		t.Skip("set PHONE_SAMPLE_IMAGE to verify against a real photo")
	}
	data, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}
	variants, w, h, err := images.ProcessUpload(data, filepath.Base(srcPath))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("ORIGINAL %s: %dx%d, %d bytes", filepath.Base(srcPath), w, h, len(data))
	for _, name := range []string{"thumb", "medium", "large", "original"} {
		v := variants[name]
		t.Logf("%-8s key=%-45s %4dx%-4d %7d bytes format=%-4s q=%-2d reused=%v",
			name, v.Key, v.Width, v.Height, len(v.Data), v.Format, v.Quality, v.Reused)
	}
	if outDir := os.Getenv("SAMPLE_OUT_DIR"); outDir != "" {
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			t.Fatal(err)
		}
		for name, v := range variants {
			// one file per distinct payload (reused sizes share the original file)
			if v.Reused && name != "original" {
				continue
			}
			if err := os.WriteFile(filepath.Join(outDir, name+"."+v.Format), v.Data, 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
}
