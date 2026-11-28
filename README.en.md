# DeLens

[English](README.en.md) | [中文](README.md)

DeLens is an audit, cost control, and custom risk classification gateway for decision APIs compatible with System One and Decisions protocols. The project is built as a single Go binary, uses PostgreSQL to store configuration and audit data, and includes an embedded Vue 3 management console.

Any decision upstream compatible with the System One or Decisions protocol is supported; DeLens is not tied to a specific caller or upstream provider.

## Tech Stack

- **Backend**: Gin, GORM, pgx, zap, PostgreSQL 16+
- **Frontend**: Vue 3, Vite, Headless UI, Pinia
- **Database Migration**: goose
- **See**: [ADR-0006](docs/adrs/0006-tech-stack.md)

## Current Stage

The repository is currently in the design and initialization phase. The first phase focuses on solidifying protocol boundaries, domain vocabulary, risk decision logic, and verifiable performance baselines, before implementing the minimal protocol adapter layer and rule engine.

## Local Development

```powershell
go build ./...
go vet ./...
go test ./...                 # unit tests and architecture (import direction) tests
go test -race ./...           # race detector, requires cgo (CI runs it on Linux)
go run ./cmd/server serve     # listens on :8080 by default, GET /healthz for liveness
go run ./cmd/server migrate up      # database migrations (up / down rolls back one step / status)
```

- Configuration comes only from environment variables (prefix `DELENS_`) and command-line flags; flags win. See `internal/config` for the full key list.
- Database: `docker compose -f docker-compose.dev.yml up -d` starts a local PostgreSQL 16; set `DELENS_DATABASE_URL=postgres://delens:delens@localhost:55432/delens?sslmode=disable`. Integration tests use `DELENS_TEST_DATABASE_URL` (any database on the server; tests create and drop temporary databases) and run with `go test -tags integration ./...`; CI fails instead of skipping when the variable is missing.
- Connection budget: `DELENS_DB_MAX_CONNS` (GORM pool) plus one dedicated LISTEN connection must not exceed `DELENS_DB_CONN_BUDGET`.
- OIDC settings cannot be supplied through environment variables or files; they are written to the database only through the initialization UI.
- Environment variables (besides those mentioned above):

  | Variable | Default | Description |
  | --- | --- | --- |
  | `DELENS_RULES_RECONCILE_INTERVAL` | `1m` | Interval of the periodic rule-snapshot reconciliation; a fallback reload when notifications are lost |
  | `DELENS_APP_KEY` | none (required) | Base64 of the 32-byte application key that encrypts the stored OIDC client secret; never logged |
  | `DELENS_DEV_ALLOW_HTTP_ISSUER` | `false` | Local development only: allow loopback HTTP for the issuer, discovery and redirect URI |
  | `DELENS_UPSTREAM_SYSTEMONE_URL` / `DELENS_UPSTREAM_DECISIONS_URL` | empty (unconfigured) | Full request URL of the decision upstream per protocol (phase 1: one endpoint per protocol, upstream protocol equals caller protocol); must not embed a username or password |
  | `DELENS_UPSTREAM_SYSTEMONE_API_KEY` / `DELENS_UPSTREAM_DECISIONS_API_KEY` | none | Credential for the matching upstream, sent as `Authorization: Bearer`; read from the environment only, never written to logs or audit |
  | `DELENS_UPSTREAM_TIMEOUT` | `30s` | Total timeout of one upstream request (including reading the body); the default is an implementation choice, not verified against any upstream |
  | `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `4194304` | Upstream response body limit in bytes; the default is an implementation choice, not verified against any upstream |
- The required Go version is the `go` directive in `go.mod` (currently 1.26).
- The frontend lives in `web/` (Vue 3 + Vite + TypeScript; requires Node.js 22+ and npm). `npm run build` writes its output to `internal/webui/assets`, which the Go binary embeds. The server still compiles without a frontend build; visiting `/` then shows a Chinese placeholder page ("frontend not built yet").
- Frontend development: start the backend with `go run ./cmd/server serve` (default `127.0.0.1:8080`), then run `npm ci && npm run dev` in `web/` and open the Vite URL (default `http://localhost:5173`). `/api`, `/v1` and `/auth` are proxied to `http://127.0.0.1:8080`; set the `DELENS_DEV_BACKEND` environment variable if the backend listens elsewhere.
- Frontend checks: `npm run typecheck`, `npm test`, `npm run build` (run inside `web/`).

### Manual smoke test: initialization and login (TASK-21)

Use this flow to check the initialization and login pages by hand. It uses placeholder data; automated tests never need a real IdP. The in-repo fake OIDC provider (`internal/auth/fakeidp`) is for Go tests only and cannot run standalone, so the manual flow needs a reachable OIDC provider (a self-hosted Keycloak or Dex, or a real IdP).

1. Start a local PostgreSQL and migrate: `docker compose -f docker-compose.dev.yml up -d`, set `DELENS_DATABASE_URL`, run `go run ./cmd/server migrate up`.
2. Generate an application key and start the server (PowerShell example, placeholder value, never commit it): `$env:DELENS_APP_KEY = [Convert]::ToBase64String((1..32 | % { [byte](Get-Random -Max 256) }))`; for an HTTP IdP on this machine also set `$env:DELENS_DEV_ALLOW_HTTP_ISSUER = 'true'`; then `go run ./cmd/server serve`. The one-time initialization token is printed once in the log; copy it (it is printed only once; restart the server to get a new one).
3. Register a client at the IdP with the callback URL `http://localhost:8080/auth/callback` (same origin as the site you open; `http://localhost:5173/auth/callback` when using `npm run dev`), and note the client id and client secret.
4. Open the site in a browser: you are redirected to `/init`. Submitting an empty form shows Chinese validation messages. Fill in the issuer (a placeholder such as `https://idp.example.com`), client id, client secret (password field), redirect URI (pre-filled with the current site's callback), an optional tenant/domain constraint (e.g. `email_domain=example.com`) and the initialization token, then submit. The client secret field is cleared the moment you submit and is never shown again; a wrong issuer shows the discovery failure message.
5. After a successful submit the page shows the "verify login" step. Click "开始验证登录" to go to the IdP and sign in with the account that should become the first admin. Afterwards the browser stays on `/auth/callback` and shows `{"state":"active","verified":true}`; that is the backend's JSON response to the verification callback and is expected. Open the site home page again: you land on the home page, and `/init` now redirects back to it.
6. Sign in with another account (private window): you see the "等待管理员授权" (waiting for admin approval) page. In the admin window open "用户管理", choose "授权" from that user's "操作" menu and confirm; after a refresh the user reaches the home page. Then "撤销" the user and confirm; their session is invalidated immediately.
7. Revoking the last admin returns "不能撤销最后一名管理员" (the admin's own "撤销" menu item is disabled).
8. In the developer tools check Application → Local Storage / Session Storage: no secret or session token (the session lives only in the HttpOnly cookie `delens_session`; Session Storage may contain vue-router's scroll-position key `vue-router:scroll`, which holds no sensitive data). The address bar and request URLs contain no secret or token.

> The page behaviour is covered by Vitest (fetch mocked); an end-to-end run against a real IdP is not automated.

## Documentation

- [Technical Specification](docs/specs/decision-audit-gateway.md)
- [Initialization Plan](docs/plans/initialization.md)
- [Research](docs/research/)
- [Architecture Decisions](docs/adrs/)
- [Domain Vocabulary](CONTEXT.md)

## Development Conventions

- Code comments, documentation, and commit messages use Chinese.
- Git commits follow conventional commit format, e.g., `feat(protocol): add System One adapter`.
- Commit types and scopes use English, commit descriptions use Chinese.
- All protocol-level changes must be accompanied by updates to specifications, fixtures, and tests.

## License

This project is licensed under Apache License 2.0. See [LICENSE](LICENSE).
