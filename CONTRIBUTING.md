# Contributing to Zencial

Thanks for helping out. Zencial is a Danish/EU social network; the web app lives in
[zc-frontend](https://github.com/gustaavik/zc-frontend) and the API in [zc-backend](https://github.com/gustaavik/zc-backend).

## Before you start

- **Bugs and ideas:** open an issue first for anything bigger than a small fix, so we can agree on the approach before you spend time on it.
- **Security problems:** do not open a public issue. Email hej@zencial.net with the details and we will reply there.
- **Setup:** see the README for how to run it locally.

## Checks

Run these before you open a pull request:

```sh
gofmt -l .        # must print nothing
go vet ./...
go test ./...     # the Stripe webhook test also needs TEST_DATABASE_URL, see the README
```

- One folder per feature under `internal/`; dependencies point inwards (see Layout in the README).
- Schema changes go in a new file in `migrations/`; never edit one that has shipped.
- API errors use `core.Invalid("code")`; the code is also a translation key in the frontend (`err_code`).

## Pull requests

- One change per pull request, with a short description of what and why.
- Keep the diff small and in the style of the code around it.
- Add or update a test when you change behaviour.
- User data stays in the EU and private messages stay end-to-end encrypted: changes that weaken either will not be merged.

## License

Zencial is licensed under the AGPL-3.0 with attribution terms (see [LICENSE](LICENSE)). By opening a pull request you
agree that your contribution is released under the same license.
