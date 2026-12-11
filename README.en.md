<p align="center">
  <img src="web/public/favicon.svg" alt="DeLens" width="96" height="96" />
</p>

<h1 align="center">DeLens</h1>

<p align="center">
  <strong>A programmable decision API audit, risk-control and cost-control gateway</strong><br />
  Millisecond local short-circuit to cut cost · dynamic custom risk-category injection · cross-type result backfill · native Langfuse / OTLP observability
</p>

<p align="center">
  <a href="README.md">中文</a> | <strong>English</strong>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Go-1.26-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go 1.26" />
  <img src="https://img.shields.io/badge/PostgreSQL-16%2B-4169E1?style=flat-square&logo=postgresql&logoColor=white" alt="PostgreSQL 16+" />
  <img src="https://img.shields.io/badge/Vue-3-4FC08D?style=flat-square&logo=vuedotjs&logoColor=white" alt="Vue 3" />
  <img src="https://img.shields.io/badge/OTLP%20%26%20Langfuse-Observability-FF6B35?style=flat-square" alt="OTLP & Langfuse" />
  <img src="https://img.shields.io/badge/License-Apache--2.0-blue?style=flat-square" alt="Apache-2.0" />
</p>

---

> **DeLens** sits between AI gateways / business callers and decision-service upstreams, and is compatible with both the **System One** and **Decisions** protocols.
> It replaces rigid "forward everything + hard keyword blocking" with **local high-speed short-circuit + dynamic category injection + seamless cross-type backfill + end-to-end audit tracing**. It ships as a single Go binary with a built-in Vue 3 console and a PostgreSQL-backed hot-reload engine.

## Why DeLens?

Whether you run your own LLM content-safety gateway or manage risk policy across a multi-tenant API distribution, talking to a decision upstream directly usually runs into these problems:

| Problem | Direct upstream / rigid rule matching | With DeLens |
| :--- | :--- | :--- |
| **Cost and latency** | Every request goes upstream whether or not it is safe, which is slow and expensive; regex alone produces false positives | **Local pre-screening + profile short-circuit (`MISS_BYPASS`)**: AC automaton / regex / allowlist screen in milliseconds. On a miss, a safe response is returned locally from verified fixtures and question profiles. **Blind-test sampling** keeps measuring recall |
| **Rigid risk dimensions** | Fixed upstream question types cannot cover enterprise-specific compliance, business red lines or fine-grained topics | **Custom categories + three injection modes**: rule-grouping-only categories, or categories injected upstream (`append` / `replace` / `full_replace`). **Policy groups** bind different behavior to different caller API keys |
| **Controlling the response on a hit** | A hit can only produce a hard error or is tied to the upstream's own question types, so the caller's existing contract breaks | **Explicit cross-type backfill and safe synthesis**: backfill binary / categorical / ordinal verdicts into the caller's target question, strip injected `__delens_*` questions automatically, and set Fail-Open / Fail-Close per category |
| **Black-box debugging and privacy** | Which key hit which rule, and how long injection took, is buried in text logs; persisting raw text is a leak risk | **Zero-raw-text audit + Langfuse / OTLP export**: local audit stores no sensitive raw text by default and supports tiered **GC** for long / short retention. An isolated async queue exports structured traces, logs and scores to **Langfuse** or generic **OTLP** |

---

## Preview

The embedded console's overview (demo data). The console UI is currently Chinese-only.

![Console overview](docs/assets/console-overview.png)

**A hit request in Langfuse**: the trace carries protocol, route state and retention tier tags, with the gateway root span and the upstream-call generation underneath, plus per-category scores.

![Langfuse trace](docs/assets/langfuse-trace.png)

---

## How It Works

DeLens keeps both the caller-side and upstream-side protocols intact while doing authentication, pre-screen short-circuit, category injection, result backfill and async audit export:

![How DeLens works](docs/assets/architecture.en.png)

| Route result | When it happens | Upstream call? |
| :--- | :--- | :--- |
| `MISS_BYPASS` local short-circuit | Pre-screen missed, and every question type in the request has a verified fixture and a profile safe value | No |
| Inject and forward | A rule hit, a blind-test sample, or an "always inject" category exists | Yes (with injected questions) |
| `MISS_FORWARD` passthrough | Short-circuit is impossible (no profile, unsupported feature, etc.). The request is forwarded unchanged and the reason code is recorded | Yes (no injection) |

---

## Key Features

### 1. Configuration as risk control: custom categories, cross-type backfill and three injection modes

No business-code changes are needed. In the console under **Config → Categories**, follow this path to define a risk dimension that is injected upstream and can backfill the caller's answer:

![Custom category and backfill flow](docs/assets/category-config-flow.en.png)

> For bulk changes you can also paste JSON on the **Config import / export** page; see [config.import.example.json](docs/examples/config.import.example.json).

The actual editor in the console (a categorical category backfilling into a binary target question):

![Category editor](docs/assets/category-editor.png)

- **Three injection modes**:
  - `append`: keeps the caller's original questions and appends `__delens_<code>` injected questions. On a hit, the target question's answer is overridden.
  - `replace`: removes the taken-over caller questions before forwarding, and synthesizes their answers on return from the hit result or the safe-value template.
  - `full_replace`: also keeps caller questions that are not taken over but whose profile allows synthesis out of the upstream request, answering them locally with the profile safe value. This leaves the whole upstream question budget to injected questions.
- **Explicit cross-type backfill**: backfill across the universal risk-standard types (`binary` / `categorical` / `ordinal`). The gateway also builds a **cache of observed caller target questions** (no request text) that you can pick from in a dropdown.
- **Policy groups**: bind a policy group to a caller API key (`dlns-…`) to override injection mode, the set of injected categories and the blind-test sampling rate.

### 2. Native Langfuse and OTLP observability

DeLens never stores sensitive raw text in the local `audit_events` table. It exports end-to-end data through a separate bounded async queue (default capacity `1024`, never blocks the main request):

- **Langfuse mode**: sends to `<langfuse_base_url>/api/public/otel/v1/traces`, naming the trace `delens:<protocol>:<route_state>` and linking the gateway root span `delens.decision.audit` to the upstream-call child span `delens.upstream.decision` (a generation in Langfuse). Supports `hit_only` / `all` filtering, optional redacted or truncated payloads, and extra scores posted to `/api/public/scores` (`delens.<code>.triggered`, `probability`, `level`, `option_index`).
- **Generic OTLP/HTTP mode**: `traces` and `logs` signals, `protobuf` / `json` encodings, gzip compression. Works with any OTLP/HTTP-compatible collector such as the OpenTelemetry Collector.
- **Encrypted and hot-reloaded**: export credentials are encrypted at rest with `DELENS_APP_KEY` (AES-256-GCM). In the console under **Audit → Retention & export settings** you can send a test event and watch queue depth and sent / failed / dropped counters.

> [!NOTE]
> How Langfuse Cloud and different self-hosted Langfuse versions handle OTLP attributes, and the rate limits on its score API, still need to be verified against the deployed version. The current behavior follows the standard OTLP contract and Langfuse's public API docs.

> Screenshots show the console, whose UI is currently Chinese-only.

**Console → Audit → Retention & export settings**: tiered GC, Langfuse export settings, and queue / sent / failed counters.

![Audit retention and export settings](docs/assets/audit-settings.png)

### 3. Production-grade routing HA and hot reload

- **Per-protocol pools and passive circuit breaking**: separate multi-endpoint upstream account pools for `systemone` and `decisions`, with priority + weighted round-robin, optional `model` rewrite, 429 cooldown and in-request failover.
- **Zero-restart hot reload**: after rules, categories, question profiles, policy groups, upstream accounts or export settings change, PostgreSQL `LISTEN/NOTIFY` rebuilds and atomically swaps the in-memory snapshot.
- **Tiered audit GC**: independent TTLs for long-term hit events (`long`, default 180 days) and short-term pass-through events (`short`, default 3 days). Across multiple instances, a PostgreSQL advisory lock serializes batched cleanup.

---

## Quick Start

You only need Docker and Docker Compose. The steps below start PostgreSQL 16 and DeLens, import a set of sample rules, and verify the result with `curl`.

### 1. Start everything with one command

```bash
git clone https://github.com/EquentR/delens.git && cd delens
echo "DELENS_APP_KEY=$(openssl rand -base64 32)" > .env
docker compose up -d
```

Compose pulls the published DeLens image, waits for the database to become ready, then starts DeLens and applies database migrations automatically. You do not need to start a database or a frontend separately. The service listens on `http://localhost:8080`.

> `DELENS_APP_KEY` in `.env` encrypts upstream credentials, so back it up. If you lose it, saved upstream credentials can no longer be decrypted.
> To build the image from the current source instead, use `docker compose up -d --build`.

### 2. Initialize the admin and issue a key

1. Open `http://localhost:8080`. The first visit shows the **DeLens initialization** page, where you register the first administrator (password of at least 12 characters). Do this right away, because the page closes permanently afterwards.
2. Open **Access**, click **+ Issue key**, and copy the key that starts with `dlns-`. It is shown only once.

```bash
export DLNS_KEY="dlns-your-key"
```

### 3. Import the sample rules

The image ships a sample config. A keyword rule `示例关键词` ("sample keyword") is tied to the custom category `fraud_risk`, and a hit backfills the caller's question `caller_q1` with a high-risk value. The config also declares a safe value for `caller_q1`, so requests that miss can be answered locally.

```bash
docker compose exec delens delens config import /etc/delens/config.import.example.json
```

You can view and edit everything under **Config → Rules / Categories / Question profiles** in the console. Saves take effect immediately, with no restart.

### 4. Send requests with curl

**Text that does not match any rule**: DeLens answers locally with the safe value and makes no upstream call.

```bash
curl -s -X POST http://localhost:8080/v1/systemone \
  -H "Authorization: Bearer $DLNS_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "jev-latest",
    "state": "The weather is nice today, any weekend trip ideas?",
    "questions": {
      "caller_q1": { "type": "noul", "instructions": "Is this message fraudulent?" }
    }
  }'
# {"model":"jev-latest","answers":{"caller_q1":{"type":"noul","noul":0.02}},...}
```

**Text that matches a rule**: the request must go to a decision upstream for review, so add one first. Under **Access**, in the System One upstream pool, click **Add upstream account**, enter the upstream URL and credential, run **Test connection**, then save. If the upstream runs on the host machine, use `http://host.docker.internal:<port>` as the URL.

```bash
curl -s -X POST http://localhost:8080/v1/systemone \
  -H "Authorization: Bearer $DLNS_KEY" \
  -H "Content-Type: application/json" \
  -d '{
    "model": "jev-latest",
    "state": "This message contains 示例关键词, please wire me the money now.",
    "questions": {
      "caller_q1": { "type": "noul", "instructions": "Is this message fraudulent?" }
    }
  }'
```

DeLens sends `fraud_risk` upstream as an injected question. When the upstream's probability reaches 0.8, DeLens backfills `caller_q1` with `1` and strips the injected question from the response.

> Without an upstream, a matching request cannot be reviewed, so DeLens follows the fallback policy and returns the safe value from the question profile. The route state in the audit log is `UPSTREAM_FALLBACK`. If you see it, check the upstream configuration first.

### 5. Check the results

Open **Overview** in the console for the local short-circuit rate and recent hits. Open **Audit** and click **Details** on a record to see the matched rule and per-category verdicts.

Stop the service with `docker compose down`. Add `-v` to delete the database data as well.

> **Remote HTTP access**: session cookies set `Secure` by default, so browsers only keep them over HTTPS or on `localhost` / `127.0.0.1`. If you open the console over plain HTTP through a LAN IP, forward the port over an SSH tunnel, or set `DELENS_DEV_INSECURE_COOKIE=true` on the `delens` service in non-production environments.

<details>
<summary>Run from source (local development)</summary>

```bash
# Start only the development PostgreSQL (host port 55432)
docker compose -f docker-compose.dev.yml up -d

export DELENS_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/delens?sslmode=disable"
export DELENS_APP_KEY="$(openssl rand -base64 32)"
go run ./cmd/server serve

# Frontend dev server (listens on 5173, proxies /api, /v1, /auth to 127.0.0.1:8080)
cd web && pnpm install && pnpm run dev

# Or build the frontend and package everything into one binary with the embedded console
cd web && pnpm install --frozen-lockfile && pnpm run build
cd .. && go build -o delens ./cmd/server
```

You can also start with a YAML config file: `go run ./cmd/server serve --config docs/examples/server.example.yaml`.

</details>

---

## Console Setup Flow

Once the service is up, everything is configured in the embedded admin console, and saves take effect immediately. The console UI is currently in Chinese; the diagram below translates its labels.

![Console setup flow](docs/assets/console-setup-flow.en.png)

Callers switch to DeLens by changing the endpoint (the Decisions endpoint is `POST /v1/decisions`):

```bash
curl -X POST http://127.0.0.1:8080/v1/systemone \
  -H "Authorization: Bearer dlns-your-api-key" \
  -H "Content-Type: application/json" \
  -d '{ ... }'
```

If you prefer the command line or want GitOps, import and export rules, categories and question profiles with the CLI:

```bash
go run ./cmd/server config import docs/examples/config.import.example.json --dry-run
go run ./cmd/server config import docs/examples/config.import.example.json
go run ./cmd/server config export --output backup.json
```

---

## Common Environment Variables

Precedence is `CLI flags > environment variables > YAML config file > defaults`. See [server.example.yaml](docs/examples/server.example.yaml) for the fully commented example:

| Variable | Default | Description |
| :--- | :--- | :--- |
| `DELENS_LISTEN_ADDR` | `:8080` | HTTP listen address |
| `DELENS_DATABASE_URL` | empty | PostgreSQL DSN. When empty, gateway endpoints return `503` |
| `DELENS_APP_KEY` | none (required with a database) | 32-byte base64 key used for AES-256-GCM encryption of upstream credentials, OIDC and export secrets |
| `DELENS_UPSTREAM_TIMEOUT` / `DELENS_UPSTREAM_MAX_RESPONSE_BYTES` | `30s` / `4194304` (4 MiB) | Default per-request upstream timeout and response size cap |
| `DELENS_LOG_LEVEL` / `DELENS_LOG_FILE` | `info` / empty | Log level and file path (setting a path enables rotation and gzip compression) |
| `DELENS_MAX_REQUEST_BYTES` | `16777216` (16 MiB) | Request body cap (also bounded by each protocol's own cap, e.g. 1 MiB for System One) |
| `DELENS_EXTRACT_MAX_DEPTH` / `DELENS_EXTRACT_MAX_BYTES` | `16` / `65536` | Max recursion depth and max scanned bytes for payload text extraction |
| `DELENS_FIXTURES_MIN_LEVEL` | `doc-derived` | Minimum fixture provenance level required for local short-circuit (`doc-derived` / `captured`) |
| `DELENS_DEFAULT_DEGRADE_POLICY` | `open` | Global default fallback policy when no category applies (`open` / `close`) |
| `DELENS_DEV_ALLOW_HTTP_ISSUER` / `DELENS_DEV_INSECURE_COOKIE` | `false` / `false` | Local / LAN debugging only. Never enable in production |

---

## Testing and Architecture Constraints

```bash
# Go unit tests, architecture-boundary tests and the race detector
go test ./...
go test -race ./...

# PostgreSQL integration and acceptance tests
DELENS_TEST_DATABASE_URL="postgres://delens:delens@127.0.0.1:55432/postgres?sslmode=disable" \
  go test -race -tags integration ./...

# Frontend type check and unit tests
cd web && pnpm run typecheck && pnpm test
```

- **Privacy and compatibility red lines**: sensitive raw text is not written to the local audit log by default. Until protocol fixtures and tests cover them, DeLens makes no unverified performance or byte-level compatibility claims about specific upstreams or external platforms (including different Langfuse deployment versions).

---

## Roadmap and Open Research Items (from ADRs)

The following are recorded in `docs/adrs/` as future work or open research and are not implemented yet:

- **Routing and protocol extensions ([ADR-0007](docs/adrs/0007-routing-bypass-injection-fallback.md))**: active scheduled health probes; cross-protocol runtime bridging; parsing and injection for `stream: true`, images and `box` features (currently passed through as `UNSUPPORTED_FEATURE`).
- **Category and policy extensions ([ADR-0005](docs/adrs/0005-universal-risk-standard-layer.md), [ADR-0010](docs/adrs/0010-category-injection-modes-and-optional-backfill.md))**: one-to-many backfill (one category covering several target questions); level-scaling mappings in the universal risk-standard layer; per-policy-group overrides of pre-screen rule sets and question profiles.
- **Storage, governance and security ([ADR-0001](docs/adrs/0001-postgresql-storage.md), [ADR-0003](docs/adrs/0003-dynamic-oidc-bootstrap.md), [ADR-0009](docs/adrs/0009-management-api-gui-config-write.md))**: automatic time-partition creation for the audit table; operator audit records for admin writes, optimistic-lock conflict prompts and API rate limiting; multi-version `DELENS_APP_KEY` rotation with re-encryption; shared OIDC authorization-code storage across instances.

---

## Docs and License

- **Documentation**: [Technical spec](docs/specs/decision-audit-gateway.md) · [Custom categories spec](docs/specs/custom-categories.md) · [Audit GC and export spec](docs/specs/audit-gc-and-telemetry.md) · [Deployment and upgrade guide](docs/deployment.md) · [ADRs](docs/adrs/) · [Domain glossary](CONTEXT.md)
- **License**: open-sourced under the [Apache License 2.0](LICENSE).
