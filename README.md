# Zencial API

[Zencial](https://zencial.net) is an open-source social network built and hosted in the EU: posts, friends, communities,
events, a marketplace and end-to-end encrypted messages, with no ad tracking and no algorithm you can't switch off.
This repo is the API; the web app is [zc-frontend](https://github.com/gustaavik/zc-frontend).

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

## Deploy (zencial.net on k3s)

Production is a single-node k3s cluster; the manifests are in `../deploy/k8s/` (Kustomize) and one script deploys:

```sh
SSH_OPTS="-i ~/.ssh/<key>" ../deploy/deploy.sh root@<server>   # DOMAIN=… to serve another hostname
```

It builds both images locally with podman, streams them into k3s over SSH (no registry), applies the manifests with
the build's tag and waits for the rollouts. The API migrates the database on start.

Browsers only talk to `zencial.net` (proxied by Cloudflare): k3s's Traefik routes `/api/*` (WebSocket included) to
this service and everything else to the SvelteKit server, and gets the certificate from Let's Encrypt over HTTP-01.
Postgres and S3 have no ingress. The API runs as one replica (see Known limits).

Before going live:

- Server: install k3s, then create `~/zencial-k8s/secrets.env` from `../deploy/k8s/secrets.env.example`. It holds
  every secret; the deploy turns it into a Kubernetes Secret. Never commit it.
- Postgres: `POSTGRES_ADMIN_PASSWORD` is the superuser `postgres` (admin work only), `POSTGRES_PASSWORD` the role
  `zencial` the API uses (owns its database, no superuser). `deploy/initdb/` creates that role, and only runs when the
  Postgres volume is empty. `../deploy/k8s/10-app-role.sh` is a copy of it, because Kustomize only reads its own folder.
- SMTP: `SMTP_ADDR` needs the port, `host:587` (STARTTLS; implicit TLS on 465 isn't supported).
- `api vapid` prints a Web Push key pair. Set both, or push subscriptions break on every restart.
- Stripe: create the webhook endpoint `https://zencial.net/api/payments/webhook` with **API version matching stripe-go v86**
  (`stripe.APIVersion`), events `checkout.session.completed`, `checkout.session.expired`, `account.updated`, `charge.refunded`.
  Enable MobilePay and cards in the Stripe dashboard. Payments are off when `STRIPE_SECRET_KEY` is empty.
- Google/Apple: redirect URI `https://zencial.net/api/auth/oauth/{google|apple}/callback`. `APPLE_CLIENT_SECRET` is a signed JWT that expires after 6 months.
- MitID: any OIDC broker (Idura/Criipto, Signicat). Set `MITID_ISSUER`, client id and secret; redirect URI `…/api/auth/oauth/mitid/callback`.
- Cloudflare must pass plain HTTP through to the server (no "Always Use HTTPS"), or certificate renewals fail.

Operating it: use the server's kubeconfig (`/etc/rancher/k3s/k3s.yaml`, with the server address changed) with
`kubectl` or Headlamp. Logs: `kubectl -n zencial logs deploy/api`. SQL: `kubectl -n zencial exec postgres-0 -- psql
-U postgres -d zencial`. A CronJob dumps the database nightly to the `postgres-backup` volume (14 days, same disk).

`deploy/docker-compose.yml` is the earlier Coolify stack, kept for reference.

Known limits (search `shortcut:` in the code): the WebSocket hub and login rate limiter are in-process, so run one API replica,
or move them to Postgres LISTEN/NOTIFY and a shared store first.

## Open source

Zencial is open source: web app at [gustaavik/zc-frontend](https://github.com/gustaavik/zc-frontend),
API at [gustaavik/zc-backend](https://github.com/gustaavik/zc-backend).
Licensed under the AGPL-3.0 with attribution terms (see [LICENSE](LICENSE)): you may use, change and host it,
but keep the copyright and "based on Zencial" notice, publish your changes, and don't present it as your own work.

Want to help? See [CONTRIBUTING.md](CONTRIBUTING.md).
