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

Clean architecture, one folder per feature. Dependencies point inwards only:

```
internal/<feature>/            domain.go   entities + the ports (interfaces) the feature needs
                               usecase.go  the rules: validation, permissions, orchestration
internal/<feature>/postgres/   repository adapter (SQL in, entities out)
internal/<feature>/httpapi/    HTTP adapter (decode request → use case → JSON presenter)
internal/<feature>/<tech>/     other adapters: marketplace/stripe, oauth/oidc, media/ffmpeg, media/s3, push/webpush
internal/core/                 shared kernel: error kinds, UserRef, MediaRef, Page, Notifier
internal/platform/             shared plumbing: httpx (errors → status, JSON, current user), pg (pool/tx wrapper that
                               turns driver errors into core errors), mail (SMTP), realtime (WebSocket hub)
cmd/api/main.go                composition root: builds adapters, injects them into use cases, mounts routes
```

Features: `auth`, `oauth` (Google, Apple, MitID), `users`, `friends`, `posts` (posts, comments, reactions, shares, feed),
`communities`, `events`, `marketplace` (listings + Stripe Connect orders), `messages`, `notifications`, `push`, `media`,
`search` (fans out to the other features' repositories), `gdpr` (export/erase), `moderation` (reports).

Rules of thumb:
- A domain/use-case package never imports pgx, chi, an SDK or an adapter. This prints nothing when that holds:
  `go list -f '{{.ImportPath}} {{join .Imports " "}}' ./internal/... | grep -vE '/(postgres|httpapi|stripe|oidc|ffmpeg|s3|webpush) |/platform/' | grep -E 'pgx|chi|stripe-go|oidc|oauth2|aws|webpush|/postgres|/httpapi|platform'`
- Use cases return `core` errors (`core.ErrNotFound`, `core.Invalid("code")`); `httpx.Fail` maps them to status codes, and the code is
  an i18n key the frontend translates.
- JSON shapes live in the `httpapi` presenters, so the database can change without breaking the frontend.
- Live events (WebSocket) are rendered by the `httpapi` packages too (`messages/httpapi.Live`, `notifications/httpapi.Live`).
- The GDPR export is the one place the database shapes the output on purpose: it is a dump of the user's own rows.

## Deploy (zencial.net on Coolify)

`deploy/docker-compose.yml` is the reference stack. Browsers only talk to `zencial.net`: Traefik routes `/api/*` (WebSocket included)
to this service and everything else to the SvelteKit server. Postgres and S3 stay internal.

Before going live:
- Postgres: Coolify generates `SERVICE_PASSWORD_POSTGRESADMIN` (superuser `postgres`, admin work only) and
  `SERVICE_PASSWORD_POSTGRES` (role `zencial`, which the API uses; it owns its database but is no superuser).
  `deploy/initdb/` creates that role, and only runs when the Postgres volume is empty.
- `api vapid` prints a Web Push key pair. Set both, or push subscriptions break on every restart.
- Stripe: create the webhook endpoint `https://zencial.net/api/payments/webhook` with **API version matching stripe-go v86**
  (`stripe.APIVersion`), events `checkout.session.completed`, `checkout.session.expired`, `account.updated`, `charge.refunded`.
  Enable MobilePay and cards in the Stripe dashboard. Payments are off when `STRIPE_SECRET_KEY` is empty.
- Google/Apple: redirect URI `https://zencial.net/api/auth/oauth/{google|apple}/callback`. `APPLE_CLIENT_SECRET` is a signed JWT that expires after 6 months.
- MitID: any OIDC broker (Idura/Criipto, Signicat). Set `MITID_ISSUER`, client id and secret; redirect URI `…/api/auth/oauth/mitid/callback`.
- If Coolify generates the routing instead of the compose labels, make sure it does **not** strip the `/api` prefix.

Known limits (search `shortcut:` in the code): the WebSocket hub and login rate limiter are in-process, so run one API replica,
or move them to Postgres LISTEN/NOTIFY and a shared store first.
