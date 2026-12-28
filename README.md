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

Needs `ffmpeg`/`ffprobe` (8.1+ for iPhone HEIC photos) on PATH, built with libwebp (the Docker image ships them; on macOS use `brew install ffmpeg-full`, which is keg-only, and put `$(brew --prefix ffmpeg-full)/bin` first on PATH). Every setting has a local default; see `.env.example`.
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
internal/<feature>/<tech>/     other adapters: marketplace/stripe, marketplace/shipmondo, membership/stripe, oauth/oidc, media/ffmpeg, media/s3, push/webpush, music/deezer
internal/core/                 shared kernel: error kinds, UserRef, MediaRef, Page, Notifier
internal/platform/             shared plumbing: httpx (errors → status, JSON, current user), pg (pool/tx wrapper that
                               turns driver errors into core errors), mail (SMTP), realtime (WebSocket hub)
cmd/api/main.go                composition root: builds adapters, injects them into use cases, mounts routes
```

Features: `auth`, `oauth` (Google, Apple, MitID), `users`, `friends`, `posts` (posts, comments, reactions, shares, feed),
`communities`, `events`, `marketplace` (listings + Stripe Connect orders, shipped with GLS or PostNord through Shipmondo), `membership` (supporter subscription through Stripe), `messages`, `notifications`, `push`, `media`,
`search` (fans out to the other features' repositories), `gdpr` (export/erase), `moderation` (reports).

Rules of thumb:

- A domain/use-case package never imports pgx, chi, an SDK or an adapter. This prints nothing when that holds:
  `go list -f '{{.ImportPath}} {{join .Imports " "}}' ./internal/... | grep -vE '/(postgres|httpapi|stripe|shipmondo|oidc|ffmpeg|s3|webpush|deezer) |/platform/' | grep -E 'pgx|chi|stripe-go|oidc|oauth2|aws|webpush|/postgres|/httpapi|platform'`
- Use cases return `core` errors (`core.ErrNotFound`, `core.Invalid("code")`); `httpx.Fail` maps them to status codes, and the code is
  an i18n key the frontend translates.
- JSON shapes live in the `httpapi` presenters, so the database can change without breaking the frontend.
- Live events (WebSocket) are rendered by the `httpapi` packages too (`messages/httpapi.Live`, `notifications/httpapi.Live`).
- The GDPR export is the one place the database shapes the output on purpose: it is a dump of the user's own rows.

## Deploy

Production deploy config (k3s manifests, secrets, rollout) lives in a private repo.

Known limits (search `shortcut:` in the code): the WebSocket hub and login rate limiter are in-process, so run one API replica,
or move them to Postgres LISTEN/NOTIFY and a shared store first.

## Open source

Zencial is open source: web app at [gustaavik/zc-frontend](https://github.com/gustaavik/zc-frontend),
API at [gustaavik/zc-backend](https://github.com/gustaavik/zc-backend).
Licensed under the AGPL-3.0 with attribution terms (see [LICENSE](LICENSE)): you may use, change and host it,
but keep the copyright and "based on Zencial" notice, publish your changes, and don't present it as your own work.

Want to help? See [CONTRIBUTING.md](CONTRIBUTING.md).
