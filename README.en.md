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
