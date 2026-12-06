// Command server runs the ByteFlyo Shop website (Go, single binary).
package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	_ "github.com/lib/pq"
	"phonepricebd/internal/handlers"
	"phonepricebd/internal/store"
)

func main() {
	loadEnv(".env")
	dsn := env("DATABASE_URL", "postgres://phonepricebd:phonepricebd@localhost:5432/phonepricebd?sslmode=disable")
	port := env("PORT", "8080")
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	st, err := store.Open(dsn)
	if err != nil {
		slog.Error("postgres unavailable", "err", err)
		os.Exit(1)
	}
	defer st.DB.Close()
	h := &handlers.Handler{Store: st, TemplateDir: "web/templates"}
	// Image storage: R2 when all five R2_* vars are set, local dev stub
	// when STORAGE=local (see .env.example). Never hardcodes credentials.
	handlers.SetImageStorage(nil)

	mux := http.NewServeMux()
	// Static assets (CSS/JS/uploads) — long cache, immutable-ish.
	mux.Handle("/static/", http.StripPrefix("/static/", cacheHeaders(http.FileServer(http.Dir("web/static")))))

	// Public site.
	mux.HandleFunc("/", h.Home)
	// Product pages: /phone/{slug} stays canonical for phones (v1 URLs);
	// /product/{slug} is the generic route every other category uses.
	mux.HandleFunc("/phone/", h.ModelPage)
	mux.HandleFunc("/phone/{slug}/variant", h.VariantFragment)
	mux.HandleFunc("/product/", h.ModelPage)
	mux.HandleFunc("/product/{slug}/variant", h.VariantFragment)
	mux.HandleFunc("/category/", h.CategoryPage)
	mux.HandleFunc("/brands", h.BrandIndex)
	mux.HandleFunc("/brand/", h.BrandPage)
	mux.HandleFunc("/budget/", h.BudgetList)
	mux.HandleFunc("/search", h.Search)
	mux.HandleFunc("/compare", h.Compare)
	mux.HandleFunc("/upcoming", h.Upcoming)
	mux.HandleFunc("/upcoming/alert", h.UpcomingAlert)
	mux.HandleFunc("/guides", h.GuideIndex)
	mux.HandleFunc("/guide/", h.GuidePage)
	mux.HandleFunc("/about", h.StaticPage)
	mux.HandleFunc("/contact", h.StaticPage)
	mux.HandleFunc("/privacy", h.StaticPage)
	mux.HandleFunc("/sitemap.xml", h.Sitemap)
	mux.HandleFunc("/health", h.Health)

	// Admin — wired by handlers.AdminRoutes (see internal/handlers/admin.go).
	handlers.AdminRoutes(mux, h)

	handler := securityHeaders(rateLimit(requestLog(mux)))
	srv := &http.Server{
		Addr:         ":" + port,
		Handler:      handler,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 15 * time.Second,
		IdleTimeout:  60 * time.Second,
	}
	go func() {
		slog.Info("listening", "port", port)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			slog.Error("server error", "err", err)
			os.Exit(1)
		}
	}()
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)
	<-stop
	slog.Info("shutting down")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// loadEnv reads KEY=VALUE lines from path (ignores comments/blank lines).
func loadEnv(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(b), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if _, exists := os.LookupEnv(strings.TrimSpace(k)); !exists {
			_ = os.Setenv(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
}

func cacheHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=86400")
		next.ServeHTTP(w, r)
	})
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self' https://unpkg.com https://cdn.jsdelivr.net 'unsafe-inline'; style-src 'self' https://cdn.jsdelivr.net 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'")
		next.ServeHTTP(w, r)
	})
}

// rateLimit is a simple in-memory per-IP limiter: 120 req/min per IP.
type limiter struct {
	mu   sync.Mutex
	hits map[string][]time.Time
}

var lim = &limiter{hits: map[string][]time.Time{}}

func rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := strings.Split(r.RemoteAddr, ":")[0]
		now := time.Now()
		lim.mu.Lock()
		h := lim.hits[ip]
		var kept []time.Time
		for _, t := range h {
			if now.Sub(t) < time.Minute {
				kept = append(kept, t)
			}
		}
		if len(kept) >= 120 {
			lim.mu.Unlock()
			http.Error(w, "Too many requests", http.StatusTooManyRequests)
			return
		}
		lim.hits[ip] = append(kept, now)
		lim.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

func requestLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		slog.Info("request", "method", r.Method, "path", r.URL.Path, "ms", time.Since(start).Milliseconds())
	})
}
