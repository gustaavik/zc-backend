// Command api is the Zencial HTTP API. It also runs the video worker.
package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	stripeapi "github.com/stripe/stripe-go/v86"

	"zencial/internal/analytics"
	analyticshttp "zencial/internal/analytics/httpapi"
	analyticspg "zencial/internal/analytics/postgres"
	"zencial/internal/auth"
	authhttp "zencial/internal/auth/httpapi"
	authpg "zencial/internal/auth/postgres"
	"zencial/internal/communities"
	communityhttp "zencial/internal/communities/httpapi"
	communitypg "zencial/internal/communities/postgres"
	"zencial/internal/core"
	"zencial/internal/events"
	eventhttp "zencial/internal/events/httpapi"
	eventpg "zencial/internal/events/postgres"
	"zencial/internal/friends"
	friendhttp "zencial/internal/friends/httpapi"
	friendpg "zencial/internal/friends/postgres"
	"zencial/internal/gdpr"
	gdprhttp "zencial/internal/gdpr/httpapi"
	gdprpg "zencial/internal/gdpr/postgres"
	"zencial/internal/invites"
	invitehttp "zencial/internal/invites/httpapi"
	invitepg "zencial/internal/invites/postgres"
	"zencial/internal/marketplace"
	markethttp "zencial/internal/marketplace/httpapi"
	marketpg "zencial/internal/marketplace/postgres"
	"zencial/internal/marketplace/shipmondo"
	"zencial/internal/marketplace/stripe"
	"zencial/internal/media"
	"zencial/internal/media/ffmpeg"
	mediahttp "zencial/internal/media/httpapi"
	mediapg "zencial/internal/media/postgres"
	"zencial/internal/media/s3"
	"zencial/internal/membership"
	memberhttp "zencial/internal/membership/httpapi"
	memberpg "zencial/internal/membership/postgres"
	memberstripe "zencial/internal/membership/stripe"
	"zencial/internal/messages"
	messagehttp "zencial/internal/messages/httpapi"
	messagepg "zencial/internal/messages/postgres"
	"zencial/internal/moderation"
	moderationhttp "zencial/internal/moderation/httpapi"
	moderationpg "zencial/internal/moderation/postgres"
	"zencial/internal/music"
	"zencial/internal/music/deezer"
	musichttp "zencial/internal/music/httpapi"
	"zencial/internal/notifications"
	notificationhttp "zencial/internal/notifications/httpapi"
	notificationpg "zencial/internal/notifications/postgres"
	"zencial/internal/oauth"
	oauthhttp "zencial/internal/oauth/httpapi"
	"zencial/internal/oauth/oidc"
	oauthpg "zencial/internal/oauth/postgres"
	"zencial/internal/platform/httpx"
	"zencial/internal/platform/mail"
	"zencial/internal/platform/pg"
	"zencial/internal/platform/realtime"
	"zencial/internal/posts"
	posthttp "zencial/internal/posts/httpapi"
	postpg "zencial/internal/posts/postgres"
	"zencial/internal/push"
	"zencial/internal/push/expo"
	pushhttp "zencial/internal/push/httpapi"
	pushpg "zencial/internal/push/postgres"
	"zencial/internal/push/webpush"
	"zencial/internal/search"
	searchhttp "zencial/internal/search/httpapi"
	"zencial/internal/users"
	userhttp "zencial/internal/users/httpapi"
	userpg "zencial/internal/users/postgres"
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
		pub, priv, err := webpush.GenerateKeys()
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

// run is the composition root: it builds every adapter, hands them to the use cases and mounts the routes.
func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	dbConf, err := pgxpool.ParseConfig(env("DATABASE_URL", "postgres://zencial:zencial@localhost:5432/zencial"))
	if err != nil {
		return err
	}
	// The default is one per CPU core. Some transactions wait for Stripe or the carrier, and must not hold up everyone.
	dbConf.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(ctx, dbConf)
	if err != nil {
		return err
	}
	defer pool.Close()
	if err := migrate(pool); err != nil {
		return err
	}
	db := pg.New(pool)

	blobs := s3.NewS3(env("S3_ENDPOINT", "http://localhost:9000"), env("S3_REGION", "eu-central-1"),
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

	// Delivery: live over WebSocket, Web Push when offline.
	hub := &realtime.Hub{Origins: []string{base.Host}}
	vapidPub, vapidPriv := webpush.Keys(os.Getenv("VAPID_PUBLIC_KEY"), os.Getenv("VAPID_PRIVATE_KEY"))
	pushSvc := &push.Service{Repo: pushpg.Repo{DB: db}, Presence: hub, PublicKey: vapidPub,
		Sender: expo.Router{Expo: expo.Sender{Client: &http.Client{Timeout: 10 * time.Second}},
			Web: webpush.Sender{PublicKey: vapidPub, PrivateKey: vapidPriv, Subscriber: env("VAPID_SUBSCRIBER", "mailto:hej@zencial.net")}}}
	notifySvc := &notifications.Service{Repo: notificationpg.Repo{DB: db}, Live: notificationhttp.Live{Hub: hub}, Push: pushSvc}
	var notify core.Notifier = notifySvc
	activity := analyticspg.Repo{DB: db}
	tracker := &analytics.Tracker{Repo: activity, Online: hub.Users}
	go tracker.Run(ctx)

	inviteOnly := os.Getenv("INVITE_ONLY") == "true"
	authSvc := &auth.Service{Repo: authpg.Repo{DB: db}, BaseURL: baseURL, InviteOnly: inviteOnly, Disconnect: hub.Close,
		Mail: mail.SMTP{Addr: env("SMTP_ADDR", "localhost:2525"), User: os.Getenv("SMTP_USER"), Pass: os.Getenv("SMTP_PASS"),
			From: env("MAIL_FROM", "Zencial <no-reply@zencial.net>")}}
	oauthSvc := &oauth.Service{Repo: oauthpg.Repo{DB: db}, Sessions: authSvc, InviteOnly: inviteOnly, Providers: oidc.New(baseURL, []oidc.Config{
		{Name: "google", Issuer: "https://accounts.google.com", ClientID: os.Getenv("GOOGLE_CLIENT_ID"),
			ClientSecret: os.Getenv("GOOGLE_CLIENT_SECRET"), Scopes: []string{"email", "profile"}},
		// shortcut: APPLE_CLIENT_SECRET is a pre-signed JWT that expires after 6 months; sign it in-process if that gets annoying.
		{Name: "apple", Issuer: "https://appleid.apple.com", ClientID: os.Getenv("APPLE_CLIENT_ID"),
			ClientSecret: os.Getenv("APPLE_CLIENT_SECRET"), Scopes: []string{"email", "name"}, FormPost: true},
		{Name: "mitid", Issuer: os.Getenv("MITID_ISSUER"), ClientID: os.Getenv("MITID_CLIENT_ID"),
			ClientSecret: os.Getenv("MITID_CLIENT_SECRET")},
	})}

	mediaSvc := &media.Service{Repo: mediapg.Repo{DB: db}, Blobs: blobs, Codec: ffmpeg.Transcoder{}}
	go mediaSvc.RunWorker(ctx)
	go mediaSvc.RunCleanup(ctx)

	userRepo, postRepo, communityRepo, eventRepo := userpg.Repo{DB: db}, postpg.Repo{DB: db}, communitypg.Repo{DB: db}, eventpg.Repo{DB: db}
	postSvc := &posts.Service{Repo: postRepo, Notify: notify, Tracks: deezer.Client{}}
	go postSvc.RunPollNotices(ctx)
	listingRepo := marketpg.Listings{DB: db}
	listingSvc := &marketplace.ListingService{Repo: listingRepo}
	var paymentSvc *marketplace.PaymentService
	if key := os.Getenv("STRIPE_SECRET_KEY"); key != "" {
		fee, err := strconv.ParseInt(env("PLATFORM_FEE_PERCENT", "5"), 10, 64)
		if err != nil || fee < 0 || fee > 100 {
			return errors.New("PLATFORM_FEE_PERCENT must be a whole number from 0 to 100")
		}
		paymentSvc = &marketplace.PaymentService{Orders: marketpg.Orders{DB: db}, Listings: listingRepo, Notify: notify,
			Gateway: stripe.Gateway{Client: stripeapi.NewClient(key), WebhookSecret: os.Getenv("STRIPE_WEBHOOK_SECRET")},
			BaseURL: baseURL, FeePercent: fee}
		if user := os.Getenv("SHIPMONDO_USER"); user != "" {
			carrier := shipmondo.Client{URL: env("SHIPMONDO_URL", "https://app.shipmondo.com/api/public/v3"), User: user,
				Key: os.Getenv("SHIPMONDO_KEY"), WebhookKey: os.Getenv("SHIPMONDO_WEBHOOK_KEY")}
			if carrier.Key == "" || carrier.WebhookKey == "" {
				return errors.New("SHIPMONDO_USER is set, so SHIPMONDO_KEY and SHIPMONDO_WEBHOOK_KEY must be too")
			}
			if paymentSvc.Rates, err = marketplace.ParseRates(os.Getenv("SHIPPING_RATES")); err != nil {
				return err
			}
			paymentSvc.Carrier = carrier
		} else {
			slog.Warn("SHIPMONDO_USER is not set: nothing can be ordered on the marketplace")
		}
		go paymentSvc.RunDeadlines(ctx)
	}
	legal := env("LEGAL_EMAIL", "legal@zencial.net")
	gdprSvc := &gdpr.Service{Repo: gdprpg.Repo{DB: db}, Blobs: blobs, Mail: authSvc.Mail, BaseURL: baseURL, Contact: legal, Disconnect: hub.Close}
	go gdprSvc.RunPurge(ctx)
	var members *memberhttp.Handler
	if secret := os.Getenv("MEMBERSHIP_WEBHOOK_SECRET"); secret != "" {
		key := os.Getenv("STRIPE_SECRET_KEY")
		if key == "" {
			return errors.New("MEMBERSHIP_WEBHOOK_SECRET is set, so STRIPE_SECRET_KEY must be too")
		}
		svc := &membership.Service{Repo: memberpg.Repo{DB: db}, Mail: authSvc.Mail, BaseURL: baseURL, Contact: legal,
			Gateway: memberstripe.Gateway{Client: stripeapi.NewClient(key), WebhookSecret: secret, TaxRate: os.Getenv("MEMBERSHIP_TAX_RATE")}}
		members, gdprSvc.Billing = &memberhttp.Handler{Svc: svc}, svc
	}
	market := &markethttp.Handler{Listings: listingSvc, Payments: paymentSvc}

	r := chi.NewRouter()
	r.Use(clientIP, middleware.Recoverer, metricsMiddleware, sameOrigin(base.Host))
	r.Get("/health", func(w http.ResponseWriter, r *http.Request) {
		if err := pool.Ping(r.Context()); err != nil {
			http.Error(w, "db down", http.StatusServiceUnavailable)
			return
		}
		w.Write([]byte("ok"))
	})
	r.Route("/api", func(r chi.Router) {
		r.Use(authhttp.Middleware(authSvc), analyticshttp.Track(tracker))
		r.Route("/auth", func(r chi.Router) {
			(&authhttp.Handler{Svc: authSvc, SecureCookie: secure}).Routes(r)
			(&oauthhttp.Handler{Svc: oauthSvc, BaseURL: baseURL, SecureCookie: secure}).Routes(r)
		})
		r.Route("/media", (&mediahttp.Handler{Svc: mediaSvc}).Routes)
		r.Handle("/ws", hub)
		if paymentSvc != nil {
			r.Post("/payments/webhook", market.Webhook)
			if paymentSvc.Carrier != nil {
				r.Post("/shipping/webhook", market.TrackingWebhook)
			}
		}
		if members != nil {
			r.Post("/membership/webhook", members.Webhook)
		}
		r.Group(func(r chi.Router) {
			r.Use(httpx.Require)
			if members != nil {
				members.Routes(r)
			}
			(&userhttp.Handler{Svc: &users.Service{Repo: userRepo}}).Routes(r)
			(&posthttp.Handler{Svc: postSvc}).Routes(r)
			(&musichttp.Handler{Svc: &music.Service{Catalog: deezer.Client{}}}).Routes(r)
			(&friendhttp.Handler{Svc: &friends.Service{Repo: friendpg.Repo{DB: db}, Notify: notify}}).Routes(r)
			(&communityhttp.Handler{Svc: &communities.Service{Repo: communityRepo, Notify: notify}}).Routes(r)
			(&eventhttp.Handler{Svc: &events.Service{Repo: eventRepo, Notify: notify}}).Routes(r)
			market.Routes(r)
			(&messagehttp.Handler{Svc: &messages.Service{Repo: messagepg.Repo{DB: db}, Live: messagehttp.Live{Hub: hub}, Push: pushSvc}}).Routes(r)
			(&gdprhttp.Handler{Svc: gdprSvc, SecureCookie: secure}).Routes(r)
			(&moderationhttp.Handler{Svc: &moderation.Service{Repo: moderationpg.Repo{DB: db}, Blobs: blobs, Disconnect: hub.Close,
				Mail: authSvc.Mail, BaseURL: baseURL, Contact: legal}}).Routes(r)
			(&invitehttp.Handler{Svc: &invites.Service{Repo: invitepg.Repo{DB: db}}}).Routes(r)
			(&analyticshttp.Handler{Svc: &analytics.Service{Repo: activity, Online: hub.Users}}).Routes(r)
			(&pushhttp.Handler{Svc: pushSvc}).Routes(r)
			(&notificationhttp.Handler{Svc: notifySvc}).Routes(r)
			r.Get("/search", (&searchhttp.Handler{Svc: &search.Service{People: userRepo, Posts: postRepo,
				Communities: communityRepo, Events: eventRepo, Listings: listingRepo}}).ServeHTTP)
		})
		r.NotFound(func(w http.ResponseWriter, r *http.Request) { httpx.Fail(w, r, core.ErrNotFound) })
	})

	srv := &http.Server{Addr: env("ADDR", ":8080"), Handler: r, ReadHeaderTimeout: 10 * time.Second}
	metrics := &http.Server{Addr: env("METRICS_ADDR", ":9091"), Handler: promhttp.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go metrics.ListenAndServe()
	drained := make(chan struct{})
	go func() {
		defer close(drained)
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
	<-drained // ListenAndServe returns when Shutdown starts; the last requests are still running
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

// clientIP takes the client address from X-Real-Ip, which Traefik always overwrites with its peer's address.
// Behind Cloudflare that peer is a Cloudflare edge, so then the client is CF-Connecting-IP. Only trust that header
// when the peer really is Cloudflare: anyone reaching the server directly could set it to dodge rate limits.
// Not chi's RealIP: that also trusts True-Client-IP, which clients can set freely.
func clientIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ip := r.Header.Get("X-Real-Ip"); ip != "" {
			r.RemoteAddr = ip
			if cf := r.Header.Get("CF-Connecting-Ip"); cf != "" && fromCloudflare(ip) {
				r.RemoteAddr = cf
			}
		}
		next.ServeHTTP(w, r)
	})
}

// shortcut: Cloudflare's ranges from https://www.cloudflare.com/ips/, copied by hand; refresh if they change.
var cloudflare = func() []netip.Prefix {
	var ps []netip.Prefix
	for _, s := range strings.Fields(`173.245.48.0/20 103.21.244.0/22 103.22.200.0/22 103.31.4.0/22 141.101.64.0/18
		108.162.192.0/18 190.93.240.0/20 188.114.96.0/20 197.234.240.0/22 198.41.128.0/17 162.158.0.0/15 104.16.0.0/13
		104.24.0.0/14 172.64.0.0/13 131.0.72.0/22 2400:cb00::/32 2606:4700::/32 2803:f800::/32 2405:b500::/32
		2405:8100::/32 2a06:98c0::/29 2c0f:f248::/32`) {
		ps = append(ps, netip.MustParsePrefix(s))
	}
	return ps
}()

func fromCloudflare(ip string) bool {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range cloudflare {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// sameOrigin rejects cross-site state changes. SameSite=Lax cookies already block most CSRF;
// this also covers same-site subdomains.
func sameOrigin(host string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// OAuth callbacks are cross-site POSTs (Apple form_post); the state cookie protects them.
			if o := r.Header.Get("Origin"); o != "" && r.Method != http.MethodGet && r.Method != http.MethodHead && !strings.HasSuffix(r.URL.Path, "/callback") {
				if u, err := url.Parse(o); err != nil || u.Host != host {
					httpx.Fail(w, r, core.ErrForbidden)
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
		method := r.Method
		switch method {
		case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
		default:
			method = "other" // clients can send any word, and each would be a new series kept in memory
		}
		reqDuration.WithLabelValues(method, route, strconv.Itoa(ww.Status())).Observe(time.Since(start).Seconds())
	})
}
