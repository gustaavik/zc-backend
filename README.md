# Zencial API

Go 1.27 + Postgres 18 + S3 (RustFS locally). Serves everything under `/api` on `:8080`, Prometheus metrics on `:9091`.

## Run locally

```sh
docker compose up -d          # Postgres 18, RustFS (S3 :9000, console :9001), Mailpit (SMTP :2525, UI :8025)
go run ./cmd/api              # migrates the database on start
```

Needs `ffmpeg`/`ffprobe` on PATH (the Docker image ships them). Every setting has a local default; see `.env.example`.
Run the frontend from `../frontend` with `bun run dev`; Vite proxies `/api` here.

Tests: `go test ./...`. The Stripe webhook test also needs `TEST_DATABASE_URL=postgres://zencial:zencial@localhost:5432/zencial`.

Make someone an admin (moderation queue at `/admin`):
`psql … -c "update users set is_admin = true where handle = '…'"`

## Layout

- `cmd/api` wiring only
- `internal/<domain>`: `auth`, `users`, `friends`, `posts` (posts, comments, reactions, shares, feed), `communities`, `events`,
  `marketplace` (listings + Stripe Connect payments), `messages`, `notifications`, `realtime` (WebSocket hub), `push` (Web Push),
  `media` (uploads + ffmpeg worker), `search`, `oauth` (Google, Apple, MitID), `gdpr` (export/erase), `moderation` (reports)
- `internal/views` SQL fragments that build the JSON every endpoint returns, so posts look the same everywhere
- `migrations` goose SQL, embedded in the binary

## Deploy (zencial.net on Coolify)

`deploy/docker-compose.yml` is the reference stack. Browsers only talk to `zencial.net`: Traefik routes `/api/*` (WebSocket included)
to this service and everything else to the SvelteKit server. Postgres and S3 stay internal.

Before going live:
- `api vapid` prints a Web Push key pair. Set both, or push subscriptions break on every restart.
- Stripe: create the webhook endpoint `https://zencial.net/api/payments/webhook` with **API version matching stripe-go v86**
  (`stripe.APIVersion`), events `checkout.session.completed`, `checkout.session.expired`, `account.updated`, `charge.refunded`.
  Enable MobilePay and cards in the Stripe dashboard. Payments are off when `STRIPE_SECRET_KEY` is empty.
- Google/Apple: redirect URI `https://zencial.net/api/auth/oauth/{google|apple}/callback`. `APPLE_CLIENT_SECRET` is a signed JWT that expires after 6 months.
- MitID: any OIDC broker (Idura/Criipto, Signicat). Set `MITID_ISSUER`, client id and secret; redirect URI `…/api/auth/oauth/mitid/callback`.
- If Coolify generates the routing instead of the compose labels, make sure it does **not** strip the `/api` prefix.

Known limits (search `shortcut:` in the code): the WebSocket hub and login rate limiter are in-process, so run one API replica,
or move them to Postgres LISTEN/NOTIFY and a shared store first.
