<p align="center">
  <img src="web/public/favicon.svg" alt="DeLens" width="96" height="96" />
</p>

<h1 align="center">DeLens</h1>

<p align="center">
  <a href="README.md">中文</a> | <strong>English</strong>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/PostgreSQL-16%2B-4169E1?style=flat-square&logo=postgresql&logoColor=white" alt="PostgreSQL 16+" />
  <img src="https://img.shields.io/badge/Vue-3-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white" alt="Vue 3" />
  <img src="https://img.shields.io/badge/TypeScript-6-3178C6?style=flat-square&logo=typescript&logoColor=white" alt="TypeScript" />
  <img src="https://img.shields.io/badge/Vite-8-646CFF?style=flat-square&logo=vite&logoColor=white" alt="Vite" />
  <img src="https://img.shields.io/badge/Element%20Plus-2.14-409EFF?style=flat-square&logo=element&logoColor=white" alt="Element Plus" />
  <img src="https://img.shields.io/badge/License-Apache--2.0-blue?style=flat-square" alt="Apache-2.0" />
</p>

<p align="center">
  A decision API audit, cost-control, and custom risk-classification gateway compatible with System One and Decisions protocols.<br />
  Built as a single Go binary backed by PostgreSQL with an embedded Vue 3 admin console, supporting any protocol-compatible decision upstream.
</p>

---

## Key Features

- **Dual-Protocol Support**: Adapts `POST /v1/systemone` (System One) and `POST /v1/decisions` (Decisions) through a protocol-neutral universal risk standard layer.
- **Pre-Screening & Local Short-Circuit**: Screens extracted text with allowlist, keyword, and regex rules. On a miss, returns a local safe response (`MISS_BYPASS`) when all question types have verified fixtures and declared Question Profiles; otherwise forwards safely (`MISS_FORWARD`), with optional blind-test sampling.
- **Custom Categories & Injection Modes**: Supports classification-only categories and upstream-injected categories (`__delens_<code>`). Provides global **append mode** (appends injected questions alongside caller questions) **replace mode** (removes targeted caller questions before forwarding and synthesizes answers on return), and **full replace mode** (caller questions that are not taken over but whose question profile allows synthesis are also kept from the upstream and answered with the profile safe value, leaving the question budget to injected questions), with explicit backfill and Fail-Open / Fail-Close fallback.
- **Hot Reloading**: Rules, custom categories, question profiles, and upstream endpoints reload atomically across instances via PostgreSQL `LISTEN/NOTIFY` without restarting.
- **Embedded Admin Console**: Built-in local authentication (with optional OIDC binding), caller API key management, upstream configuration & connection testing, visual rule/category/profile editors, and audit log search.

## Tech Stack

- **Backend**: Go 1.26, Gin, GORM, pgx v5, zap + lumberjack (log rotation), go-oidc / oauth2, PostgreSQL 16+
- **Frontend**: Vue 3, TypeScript, Vite, Element Plus, Headless UI, Pinia, Vue Router, Vitest
- **Migrations**: goose (automatically applied on server startup)
- **Details**: [ADR-0006](docs/adrs/0006-tech-stack.md)

## Quick Start

### 1. Start PostgreSQL (Development)

```bash
docker compose -f docker-compose.dev.yml up -d
```

Default DSN: `postgres://delens:delens@127.0.0.1:55432/delens?sslmode=disable`

### 2. Start the Backend Server

Set the database URL and a 32-byte base64 application key (used to encrypt upstream credentials and OIDC secrets):

```bash
export DELENS_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/delens?sslmode=disable"
export DELENS_APP_KEY="$(openssl rand -base64 32)"
go run ./cmd/server serve
```

> Or start with a YAML config file: `go run ./cmd/server serve --config docs/examples/server.example.yaml`.  
> Listens on `:8080` by default and runs database migrations automatically. Use `GET /healthz` for liveness and `GET /readyz` for readiness.

### 3. Frontend Dev / Embedded Build

```bash
cd web
pnpm install
pnpm run dev        # Listens on 5173 and proxies /api, /v1, /auth to http://127.0.0.1:8080
```

To build and embed the frontend into the Go binary:

```bash
cd web && pnpm run build
cd .. && go build -o delens ./cmd/server
```

> **Development note (remote HTTP access / cookies)**: Session cookies set `Secure` by default, so browsers only store and send them over HTTPS or `localhost` / `127.0.0.1`. Accessing the dev server from another machine over plain HTTP via a LAN IP will cause login to return `200` while subsequent requests return `401`. Prefer forwarding `ssh -N -L 5173:127.0.0.1:5173 <user>@<host>` and opening `http://localhost:5173`, or temporarily set `DELENS_DEV_INSECURE_COOKIE=true` on the backend (never enable in production).

## Usage

### 1. Initialize the Admin Account
Open the web console on first launch. When the database has no users, it opens the initialization page to register the first local administrator (password ≥ 12 characters), after which registration is permanently closed. Optional OIDC login can be configured later under **System**.

### 2. Configure Upstreams & Issue Caller API Keys
- Open **Access** in the console to configure System One / Decisions upstream URLs and credentials and run connection tests (environment variables override database settings).
- On the same page, click **+ Issue Key** to create a caller API key (`dlns-…`).

### 3. Configure Rules, Custom Categories & Question Profiles
Manage them in the console under **Config** (or via CLI `config import` / `config export`):
- **Rules**: Keyword, regex, and allowlist rules deciding which requests require upstream inspection; supports batch keyword import.
- **Custom Categories**: Define enterprise risk dimensions for audit grouping or upstream injection, with optional explicit backfill and global append/replace/full_replace mode switching.
- **Question Profiles**: Declare standard-layer safe values for caller questions so unhit requests can short-circuit locally (`MISS_BYPASS`) or degrade safely under Fail-Open.

```bash
# CLI batch import / export examples
go run ./cmd/server config import docs/examples/config.import.example.json --dry-run
go run ./cmd/server config import docs/examples/config.import.example.json
go run ./cmd/server config export --output backup.json
```

### 4. Call the Decision Gateway

Send decision requests to DeLens with the issued caller API key:

```bash
curl -X POST http://127.0.0.1:8080/v1/systemone \
  -H "Authorization: Bearer dlns-your-api-key" \
  -H "Content-Type: application/json" \
  -d '{ ... }'
```

The Decisions endpoint is `POST /v1/decisions`. All hit, bypass, forward, injection, and fallback outcomes can be inspected under **Audit** and **Overview** (sensitive raw text is not stored in audit logs by default).

## Common Environment Variables

See [server.example.yaml](docs/examples/server.example.yaml) for the full configuration example. Precedence: `CLI flags > environment variables > config file > defaults`.

| Variable | Default | Description |
| --- | --- | --- |
| `DELENS_LISTEN_ADDR` | `:8080` | HTTP listen address |
| `DELENS_DATABASE_URL` | empty | PostgreSQL DSN; when empty, the gateway returns `503` |
| `DELENS_APP_KEY` | none (required with DB) | 32-byte base64 key for encrypting upstream credentials and OIDC secrets |
| `DELENS_UPSTREAM_TIMEOUT` / `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `30s` / `4194304` (4 MiB) | Default upstream request timeout and max response bytes (accounts managed via console) |
| `DELENS_LOG_LEVEL` / `DELENS_LOG_FILE` | `info` / empty | Log level and file path (setting a file enables automatic log rotation) |
| `DELENS_MAX_REQUEST_BYTES` | `16777216` (16 MiB) | Maximum request body bytes (gateway endpoints also enforce per-protocol caps, e.g. 1 MiB for System One) |
| `DELENS_EXTRACT_MAX_DEPTH` / `DELENS_EXTRACT_MAX_BYTES` | `16` / `65536` | Maximum recursion depth and scanned byte limit for payload text extraction |
| `DELENS_FIXTURES_MIN_LEVEL` | `doc-derived` | Minimum fixture provenance level required for short-circuit bypass (`doc-derived` / `captured`) |
| `DELENS_DEFAULT_DEGRADE_POLICY` | `open` | Default fallback degrade policy when no category applies (`open` / `close`) |
| `DELENS_DEV_ALLOW_HTTP_ISSUER` | `false` | Local dev only: allow loopback HTTP for OIDC issuer and endpoints |
| `DELENS_DEV_INSECURE_COOKIE` | `false` | Dev/LAN HTTP debugging only: omit `Secure` on session cookies |

## Testing

```bash
go test ./...                 # Go unit and architecture tests
go test -race ./...           # Race detector (requires cgo)
DELENS_TEST_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/postgres?sslmode=disable" \
  go test -race -tags integration ./...   # PostgreSQL integration & acceptance tests
```

```bash
cd web && pnpm run typecheck && pnpm test
```

## Roadmap & Unimplemented ADR Items

The following items are documented in `docs/adrs/` as future work or open research items and are not yet implemented (no commitments are made on unverified performance or byte-level compatibility metrics):

- **Routing & Upstream High Availability ([ADR-0007](docs/adrs/0007-routing-bypass-injection-fallback.md))**
  - Active scheduled health probes (per-protocol multi-account pool with priority + weighted round-robin, passive circuit breaking, and failover are implemented without active probe traffic);
  - Cross-protocol runtime bridging (currently same-protocol passthrough and injection only, with separate pools per protocol);
  - Parsing and injection for `stream: true`, images, and `box` features (currently passed through as `UNSUPPORTED_FEATURE`).
- **Custom Categories & Policy Extensions ([ADR-0005](docs/adrs/0005-universal-risk-standard-layer.md), [ADR-0010](docs/adrs/0010-category-injection-modes-and-optional-backfill.md))**
  - Cross-type backfill (e.g., mapping a binary category to a categorical option) and one-to-many backfill;
  - Per-caller API key policy bindings (independent rule sets, injected categories, and append/replace mode; currently global);
  - Ordinal level scaling strategies in the universal risk standard layer.
- **Storage, Audit & Governance ([ADR-0001](docs/adrs/0001-postgresql-storage.md), [ADR-0008](docs/adrs/0008-phase1-config-import-cli.md), [ADR-0009](docs/adrs/0009-management-api-gui-config-write.md))**
  - Automated time-partition creation, tiered TTL cleanup, and queue reliability for audit events;
  - Operator audit logging for admin write APIs, optimistic-locking conflict prompts, admin API rate limiting, and unified cross-table validation between CLI import and single-item APIs.
- **Auth & Security Enhancements ([ADR-0003](docs/adrs/0003-dynamic-oidc-bootstrap.md))**
  - Multi-version key rotation and re-encryption for `DELENS_APP_KEY` (currently `key_version = 1` only);
  - Shared OIDC auth-flow state across multi-instance deployments;
  - Login rate limiting, GUI admin role granularity/promotion, and cleanup of legacy initialization columns.

## Documentation & Conventions

- **Docs**: [Technical Spec](docs/specs/decision-audit-gateway.md) · [Custom Categories Spec](docs/specs/custom-categories.md) · [ADRs](docs/adrs/) · [Domain Glossary](CONTEXT.md)
- **Conventions**: Code comments, documentation, and commit messages are in Chinese; commits follow Conventional Commits (`type(scope): 中文说明`); update specs/ADRs before changing protocols, data models, or routing policies.

## License

Licensed under the Apache License 2.0. See [LICENSE](LICENSE).
