# <img src="web/public/favicon.svg" alt="" width="32" height="32" align="top" /> DeLens

[English](README.en.md) | [中文](README.md)

DeLens is an audit, cost control, and custom risk classification gateway for decision APIs compatible with System One and Decisions protocols. The project is built as a single Go binary, uses PostgreSQL to store configuration and audit data, and includes an embedded Vue 3 management console.

Any decision upstream compatible with the System One or Decisions protocol is supported; DeLens is not tied to a specific caller or upstream provider.

## Tech Stack

- **Backend**: Gin, GORM, pgx, zap, PostgreSQL 16+
- **Frontend**: Vue 3, Vite, Headless UI, Pinia
- **Database Migration**: goose
- **See**: [ADR-0006](docs/adrs/0006-tech-stack.md)

## Current Stage

Phase 1 is complete (TASK-01–TASK-22): protocol parsing and adapters (System One `POST /v1/systemone`, Decisions `POST /v1/decisions`), rule engine with hot snapshot reload, custom category injection and backfill, decision routing (five states: `HIT_UPSTREAM`, `MISS_SAMPLED_UPSTREAM`, `MISS_BYPASS`, `MISS_FORWARD`, `UPSTREAM_FALLBACK`), upstream client, audit event writing, OIDC initialization and sessions, admin console, and configuration import/export.

### Gateway request coverage

**Supported (Phase 1)**:

- `application/json` requests with verified question types (noul, predicate, choice, score): full pipeline — parse, extract, rule match, category injection/backfill, fallback, audit.
- Structurally invalid, unsupported-feature, or unknown-type JSON requests: forwarded to upstream as-is (`MISS_FORWARD`), no injection.
- Non-`application/json` Content-Type (multipart/form-data, etc.): **passthrough by content type** — the gateway skips Parse entirely, creates a passthrough request with reason code `UNSUPPORTED_FEATURE`, and forwards the original body with its original Content-Type to upstream, letting the upstream decide; no injection, no short-circuit.
- Returns 503 when no snapshot is ready; does not forward any request.
- Rejects locally when the body exceeds the plugin limit (System One 1 MiB, Decisions 16 MiB).

**Not supported (explicitly out of scope for Phase 1)**:

- Multiple endpoints, health checks, round-robin, retries (Phase 2).
- Cross-protocol runtime bridging (not in Phase 1).
- Streaming (`stream: true`), images, `box`, and similar features: currently passed through without parsing or injection; the upstream decides what to do (route reason `UNSUPPORTED_FEATURE`).
- No commitments on byte-level compatibility (protocol field names, error body format), cost-saving ratio (bypass percentage), or performance figures. See `docs/plans/phase-1-implementation.md` §5.7 for open information gaps.

## Local Development

```powershell
go build ./...
go vet ./...
go test ./...                 # unit tests and architecture (import direction) tests
go test -race ./...           # race detector, requires cgo (CI runs it on Linux)
go test -bench . ./internal/benchmark/   # benchmark scaffold (synthetic data, baseline only, no performance assertions)
go run ./cmd/server serve     # listens on :8080 by default, GET /healthz for liveness
go run ./cmd/server migrate up      # manual database migrations (up / down rolls back one step / status); serve already migrates automatically at startup
```

- Configuration comes only from environment variables (prefix `DELENS_`) and command-line flags; flags win. See `internal/config` for the full key list.
- Database: `docker compose -f docker-compose.dev.yml up -d` starts a local PostgreSQL 16; set `DELENS_DATABASE_URL=postgres://delens:delens@localhost:55432/delens?sslmode=disable`. Integration tests use `DELENS_TEST_DATABASE_URL` (any database on the server; tests create and drop temporary databases) and run with `go test -tags integration ./...`; CI fails instead of skipping when the variable is missing. Acceptance threshold tests (G1–G6) live in `internal/acceptance` and also carry the `integration` build tag.
- Connection budget: `DELENS_DB_MAX_CONNS` (GORM pool) plus one dedicated LISTEN connection must not exceed `DELENS_DB_CONN_BUDGET`.
- OIDC settings cannot be supplied through environment variables or files; they are written to the database only through the initialization UI.
- Environment variables (besides those mentioned above):

  | Variable | Default | Description |
  | --- | --- | --- |
  | `DELENS_LOG_LEVEL` | `info` | Log level: `debug`, `info`, `warn`, `error` (also `--log-level`) |
  | `DELENS_LOG_FILE` | empty | Log file path; when empty logs go only to stdout in console format, when set logs also write JSON to the file (also `--log-file`) |
  | `DELENS_LOG_ROTATION` | `true` | Enable log file size-based rotation |
  | `DELENS_LOG_MAX_SIZE` | `100` | Maximum size of a single log file before rotation (MiB) |
  | `DELENS_LOG_MAX_AGE` | `7` | Maximum days to retain rotated log files (0 disables age-based deletion) |
  | `DELENS_LOG_MAX_BACKUPS` | `3` | Maximum number of rotated backup files to keep (0 keeps all) |
  | `DELENS_LOG_COMPRESS` | `true` | Compress rotated log files using gzip |
  | `DELENS_RULES_RECONCILE_INTERVAL` | `1m` | Interval of the periodic rule-snapshot reconciliation; a fallback reload when notifications are lost |
  | `DELENS_APP_KEY` | none (required) | Base64 of the 32-byte application key that encrypts the stored OIDC client secret; never logged |
  | `DELENS_DEV_ALLOW_HTTP_ISSUER` | `false` | Local development only: allow loopback HTTP for the issuer, discovery and redirect URI |
  | `DELENS_DEV_INSECURE_COOKIE` | `false` | Development/LAN HTTP debugging only: omit the `Secure` attribute on session cookies (never enable in production) |
  | `DELENS_UPSTREAM_SYSTEMONE_URL` / `DELENS_UPSTREAM_DECISIONS_URL` | empty (unconfigured) | Full request URL of the decision upstream per protocol (phase 1: one endpoint per protocol, upstream protocol equals caller protocol); must not embed a username or password |
  | `DELENS_UPSTREAM_SYSTEMONE_API_KEY` / `DELENS_UPSTREAM_DECISIONS_API_KEY` | none | Credential for the matching upstream, sent as `Authorization: Bearer`; read from the environment only, never written to logs or audit |
  | `DELENS_UPSTREAM_TIMEOUT` | `30s` | Total timeout of one upstream request (including reading the body); the default is an implementation choice, not verified against any upstream |
  | `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `4194304` | Upstream response body limit in bytes; the default is an implementation choice, not verified against any upstream |
- The required Go version is the `go` directive in `go.mod` (currently 1.26).
- The frontend lives in `web/` (Vue 3 + Vite + TypeScript; requires Node.js 22+ and pnpm, which can be activated with `corepack enable`). `pnpm run build` writes its output to `internal/webui/assets`, which the Go binary embeds. The server still compiles without a frontend build; visiting `/` then shows a Chinese placeholder page ("frontend not built yet").
- Frontend development: start the backend with `go run ./cmd/server serve` (default `127.0.0.1:8080`), then run `pnpm install && pnpm run dev` in `web/` and open the Vite URL (default `http://localhost:5173`). `/api`, `/v1` and `/auth` are proxied to `http://127.0.0.1:8080`; set the `DELENS_DEV_BACKEND` environment variable if the backend listens elsewhere.
  - **Development note (remote HTTP access / cookies)**: session cookies set `Secure` by default, so browsers only store and send them over HTTPS or `localhost` / `127.0.0.1`. Accessing the dev server from another machine over plain HTTP via a LAN IP (e.g. `http://192.168.x.x:5173`) will cause login to return `200` while subsequent requests return `401`. Prefer forwarding `ssh -N -L 5173:127.0.0.1:5173 <user>@<host>` and opening `http://localhost:5173`, or temporarily set `DELENS_DEV_INSECURE_COOKIE=true` on the backend (never use in production).
- Frontend checks: `pnpm run typecheck`, `pnpm test`, `pnpm run build` (run inside `web/`).

### Manual smoke test: initialization and login (TASK-21)

Use this flow to check the initialization and login pages by hand. It uses placeholder data; automated tests never need a real IdP. The in-repo fake OIDC provider (`internal/auth/fakeidp`) is for Go tests only and cannot run standalone, so the manual flow needs a reachable OIDC provider (a self-hosted Keycloak or Dex, or a real IdP).

1. Start a local PostgreSQL: `docker compose -f docker-compose.dev.yml up -d` and set `DELENS_DATABASE_URL`. `serve` migrates the database automatically at startup, so no manual `migrate up` is needed.
2. Generate an application key and start the server (PowerShell example, placeholder value, never commit it): `$env:DELENS_APP_KEY = [Convert]::ToBase64String((1..32 | % { [byte](Get-Random -Max 256) }))`; for an HTTP IdP on this machine also set `$env:DELENS_DEV_ALLOW_HTTP_ISSUER = 'true'`; then `go run ./cmd/server serve`. The one-time initialization token is printed once in the log; copy it (it is printed only once; restart the server to get a new one).
3. Register a client at the IdP with the callback URL `http://localhost:8080/auth/callback` (same origin as the site you open; `http://localhost:5173/auth/callback` when using `pnpm run dev`), and note the client id and client secret.
4. Open the site in a browser: you are redirected to `/init`. Submitting an empty form shows Chinese validation messages. Fill in the issuer (a placeholder such as `https://idp.example.com`), client id, client secret (password field), redirect URI (pre-filled with the current site's callback), an optional tenant/domain constraint (e.g. `email_domain=example.com`) and the initialization token, then submit. The client secret field is cleared the moment you submit and is never shown again; a wrong issuer shows the discovery failure message.
5. After a successful submit the page shows the "verify login" step. Click "开始验证登录" to go to the IdP and sign in with the account that should become the first admin. Afterwards the browser stays on `/auth/callback` and shows `{"state":"active","verified":true}`; that is the backend's JSON response to the verification callback and is expected. Open the site home page again: you land on the home page, and `/init` now redirects back to it.
6. Sign in with another account (private window): you see the "等待管理员授权" (waiting for admin approval) page. In the admin window open "用户管理", choose "授权" from that user's "操作" menu and confirm; after a refresh the user reaches the home page. Then "撤销" the user and confirm; their session is invalidated immediately.
7. Revoking the last admin returns "不能撤销最后一名管理员" (the admin's own "撤销" menu item is disabled).
8. In the developer tools check Application → Local Storage / Session Storage: no secret or session token (the session lives only in the HttpOnly cookie `delens_session`; Session Storage may contain vue-router's scroll-position key `vue-router:scroll`, which holds no sensitive data). The address bar and request URLs contain no secret or token.

> The page behaviour is covered by Vitest (fetch mocked); an end-to-end run against a real IdP is not automated.

### Configuration import and export (TASK-13)

Phase 1 has no admin console. Rules, custom categories and question profiles are written to PostgreSQL through the CLI ([ADR-0008](docs/adrs/0008-phase1-config-import-cli.md)); no HTTP write endpoint exists. Run `migrate up` first and set `DELENS_DATABASE_URL`.

```powershell
go run ./cmd/server config import docs/examples/config.import.example.json --dry-run   # validate only, no database connection
go run ./cmd/server config import docs/examples/config.import.example.json             # validate -> one transaction -> notify instances
go run ./cmd/server config import config.json --prune                                  # replace the sections present in the file (deletes extra rows)
go run ./cmd/server config export --output backup.json                                  # export all configuration (UTF-8, LF)
```

The file is one JSON object; all three sections are optional. Example values are placeholders and contain no real credentials (see [config.import.example.json](docs/examples/config.import.example.json) for a complete example; user-facing texts in the example are in Chinese):

```json
{
  "schema_version": 1,
  "rules": [
    { "id": "kw-example", "kind": "keyword", "pattern": "example keyword", "enabled": true }
  ],
  "categories": [
    {
      "code": "fraud_risk", "name": "Fraud risk (example)", "criteria": "Decide whether the content involves fraud.",
      "enabled": true, "priority": 10, "degrade": "close", "kind": "binary", "question": {},
      "backfill": {
        "trigger": { "min_probability": 0.8 }, "target": { "id": "caller_q1" },
        "high_risk": { "probability": 1 }, "safe": { "probability": 0 }
      }
    }
  ],
  "profiles": [
    { "protocol": "systemone", "question_id": "caller_q1", "kind": "binary", "safe": { "probability": 0.02 } }
  ]
}
```

- **Merge by key is the default** (rules by `id`, categories by `code`, profiles by protocol + question id + kind): it only adds and updates and **never deletes**, so a partial file cannot remove existing configuration; set `enabled` to `false` to disable an entry. `--prune` replaces the sections that **appear** in the file (absent sections are untouched; `"profiles": []` with `--prune` empties that section).
- Any problem (syntax, unknown field, duplicate key, missing `enabled`, an invalid rule/category/profile) means **nothing is written**, and all problems are listed at once (item numbers start at 1). A failure inside the write transaction rolls everything back too.
- The format is strict: unknown fields (including keys that differ only in case) are rejected, so secrets, raw request/response text and OIDC settings cannot be imported.
- After a successful import, running instances reload through LISTEN/NOTIFY. Categories already in the database that fail the current validation are excluded from the snapshot with a warning in the log; everything else stays in effect.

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
