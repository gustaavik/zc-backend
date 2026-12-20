// Command api is the Zencial HTTP API. It also runs the video worker.
package main

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	stripe "github.com/stripe/stripe-go/v86"

	"zencial/internal/auth"
	"zencial/internal/communities"
	"zencial/internal/events"
	"zencial/internal/friends"
	"zencial/internal/gdpr"
	"zencial/internal/httpx"
	"zencial/internal/mail"
	"zencial/internal/marketplace"
	"zencial/internal/media"
	"zencial/internal/messages"
	"zencial/internal/moderation"
	"zencial/internal/notifications"
	"zencial/internal/oauth"
	"zencial/internal/posts"
	"zencial/internal/push"
	"zencial/internal/realtime"
	"zencial/internal/search"
	"zencial/internal/storage"
	"zencial/internal/users"
	"zencial/migrations"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if len(os.Args) > 1 && os.Args[1] == "vapid" { // `api vapid` prints a key pair for VAPID_PUBLIC_KEY / VAPID_PRIVATE_KEY
		priv, pub, err := webpush.GenerateVAPIDKeys()
		if err != nil {
			panic(err)
		}
		fmt.Printf("VAPID_PUBLIC_KEY=%s\nVAPID_PRIVATE_KEY=%s\n", pub, priv)
		return
	}
	if err := run(); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	db, err := pgxpool.New(ctx, env("DATABASE_URL", "postgres://zencial:zencial@localhost:5432/zencial"))
	if err != nil {
		return err
	}
	defer db.Close()
	if err := migrate(db); err != nil {
		return err
	}

	blobs := storage.NewS3(env("S3_ENDPOINT", "http://localhost:9000"), env("S3_REGION", "eu-central-1"),
		env("S3_ACCESS_KEY", "rustfsadmin"), env("S3_SECRET_KEY", "rustfsadmin"), env("S3_BUCKET", "zencial"))
	if err := blobs.EnsureBucket(ctx); err != nil {
		slog.Warn("bucket check failed", "err", err)
	}

	baseURL := env("BASE_URL", "http://localhost:5173")
	base, err := url.Parse(baseURL)
	if err != nil {
		return err
	}
	secure, _ := strconv.ParseBool(env("COOKIE_SECURE", strconv.FormatBool(base.Scheme == "https")))

	hub := &realtime.Hub{Origins: []string{base.Host}}
	vapidPub, vapidPriv := push.Keys(os.Getenv("VAPID_PUBLIC_KEY"), os.Getenv("VAPID_PRIVATE_KEY"))
	pusher := &push.Service{DB: db, Presence: hub, PublicKey: vapidPub, Private: vapidPriv,
		Subscriber: env("VAPID_SUBSCRIBER", "mailto:hej@zencial.net")}
	notifier := &notifications.Service{DB: db, Live: hub, Push: pusher}
	authSvc := &auth.Service{
		Store: auth.PG{DB: db}, BaseURL: baseURL,
		Mail: mail.SMTP{Addr: env("SMTP_ADDR", "localhost:2525"), User: os.Getenv("SMTP_USER"), Pass: os.Getenv("SMTP_PASS"),
			From: env("MAIL_FROM", "Zencial <no-reply@zencial.net>")},
	}
	mediaSvc := &media.Service{Store: media.PG{DB: db}, Blobs: blobs}
	go mediaSvc.RunWorker(ctx)

	oauthSvc := &oauth.Service{DB: db, Auth: authSvc, BaseURL: baseURL, SecureCookie: secure}
	oauthSvc.Configure(ctx, []oauth.ProviderConfig{
		{Name: "google", Issuer: "https://accounts.google.com", ClientID: os.Getenv("GOOGLE_CLIENT_ID"),
			ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"), Scopes: []string{"email", "profile"}},
		// shortcut: APPLE_CLIENT_SECRET is a pre-signed JWT that expires after 6 months; sign it in-process if that gets annoying.
		{Name: "apple", Issuer: "https://appleid.apple.com", ClientID: os.Getenv("APPLE_CLIENT_ID"),
			ClientSecret: os.Getenv("APPLE_CLIENT_SECRET"), Scopes: []string{"email", "name"}, FormPost: true},
		{Name: "mitid", Issuer: os.Getenv("MITID_ISSUER"), ClientID: os.Getenv("MITID_CLIENT_ID"),
			ClientSecret: os.Getenv("MITID_CLIENT_SECRET")},
	})

	var payments *marketplace.Payments
	if key := os.Getenv("STRIPE_SECRET_KEY"); key != "" {
		fee, _ := strconv.ParseInt(env("PLATFORM_FEE_PERCENT", "5"), 10, 64)
		payments = &marketplace.Payments{DB: db, Stripe: stripe.NewClient(key), WebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET"),
			BaseURL: baseURL, FeePercent: fee, Notify: notifier}
		go payments.RunAutoRelease(ctx)
	}

	r := chi.NewRouter()
	r.Use(middleware.RealIP, middleware.Recoverer, metricsMiddleware, sameOrigin(base.Host))
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		if err := db.Ping(r.Context()); err != nil {
			http.Error(w, "db down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	r.Route("/api", func(r chi.Router) {
		r.Use(authSvc.Middleware)
		r.Route("/auth", func(r chi.Router) {
			(&auth.Handler{Svc: authSvc, SecureCookie: secure}).Routes(r)
			oauthSvc.Routes(r)
		})
		r.Route("/media", (&media.Handler{Svc: mediaSvc}).Routes)
		r.Handle("/ws", hub)
		if payments != nil {
			r.Post("/payments/webhook", payments.Webhook)
		}
		r.Group(func(r chi.Router) {
			r.Use(auth.Require)
			(&users.Handler{Store: users.PG{DB: db}}).Routes(r)
			(&posts.Handler{Svc: &posts.Service{Store: posts.PG{DB: db}, Notify: notifier}}).Routes(r)
			(&friends.Handler{DB: db, Notify: notifier}).Routes(r)
			(&communities.Handler{DB: db}).Routes(r)
			(&events.Handler{DB: db}).Routes(r)
			(&marketplace.Handler{DB: db, Payments: payments}).Routes(r)
			(&messages.Handler{DB: db, Live: hub, Push: pusher}).Routes(r)
			(&gdpr.Handler{DB: db, Blobs: blobs}).Routes(r)
			(&moderation.Handler{DB: db}).Routes(r)
			pusher.Routes(r)
			notifier.Routes(r)
			r.Get("/search", (&search.Handler{DB: db}).ServeHTTP)
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { httpx.Fail(w, r, httpx.ErrNotFound) })
	})

	srv := &http.Server{Addr: env("ADDR", ":8080"), Handler: r, ReadHeaderTimeout: 10 * time.Second}
	metrics := &http.Server{Addr: env("METRICS_ADDR", ":9091"), Handler: promhttp.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go metrics.ListenAndServe()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		srv.Shutdown(sctx)
		metrics.Shutdown(sctx)
	}()
	slog.Info("listening", "addr", srv.Addr)
	if err := srv.ListenAndServe(); err != http.ErrServerClosed {
		return err
	}
	return nil
}

func migrate(db *pgxpool.Pool) error {
	goose.SetBaseFS(migrations.FS)
	if err := goose.SetDialect("postgres"); err != nil {
		return err
	}
	conn := stdlib.OpenDBFromPool(db)
	defer func(c *sql.DB) { c.Close() }(conn)
	return goose.Up(conn, ".")
}

// sameOrigin rejects cross-site state changes. SameSite=Lax cookies already block most CSRF;
// this also covers same-site subdomains.
func sameOrigin(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// OAuth callbacks are cross-site POSTs (Apple form_post); the one-time state protects them.
			if o := r.Header.Get("Origin"); o != "" && r.Method != http.MethodGet && r.Method != http.MethodHead && !strings.HasSuffix(r.URL.Path, "/callback") {
				if u, err := url.Parse(o); err != nil || u.Host != host {
					httpx.Fail(w, r, httpx.ErrForbidden)
					return
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

var reqDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
	Name: "zencial_http_request_duration_seconds", Help: "API request latency.",
}, []string{"method", "route", "status"})

func metricsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		ww := middleware.NewWrapResponseWriter(w, r.ProtoMajor)
		next.ServeHTTP(ww, r)
		route := chi.RouteContext(r.Context()).RoutePattern()
		reqDuration.WithLabelValues(r.Method, route, strconv.Itoa(ww.Status())).Observe(time.Since(start).Seconds())
	})
}
