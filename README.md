# threads-instagram-mcp-enrichment-byok

**Zero-dependency Go BYOK external enrichment sidecar and standalone MCP server** implementing the neutral `/v1` JSON HTTP contract for [`threads-instagram-mcp`](https://github.com/salacoste/threads-instagram-mcp) (`v1.6.0+`).

- **100% Go standard library (`CGO_ENABLED=0`)** — tiny static binary, zero third-party supply-chain dependencies.
- **5 pluggable upstream adapters** — `mock`, `modash`, `hypeauditor`, `apify`, and `dwh` (Snowflake / BigQuery / ClickHouse REST proxies).
- **Two deployment topologies** — hardened HTTP(S) `/v1` sidecar for `threads-instagram-mcp` (`intel_byok_enrich`) OR standalone read-only stdio MCP server (`mcp` subcommand).
- **Structural Meta-credential isolation** — zero access to Meta OAuth tokens, refresh tokens, or Meta Ad Library tokens.

> Русская версия документации: [README.ru.md](README.ru.md)

## Architecture

```text
+-----------------------------------+        HTTPS POST /v1/*        +-----------------------------------------+
|      threads-instagram-mcp        | -----------------------------> | threads-instagram-mcp-enrichment-byok   |
|  - Meta OAuth vault (isolated)    |  Bearer vault:intel.byok.<id>  |  - Constant-time Bearer auth + RPS cap  |
|  - intel_byok_enrich (netguard)   | <----------------------------- |  - Pluggable adapter (mock/modash/...)  |
|  - competitor_snapshots (tagged)  |   <= 2 MiB JSON, 0 redirects   |  - Zero access to Meta OAuth tokens     |
+-----------------------------------+                                +-----------------------------------------+
                                                                                        |
                                                                      HTTPS (SSRF-guarded, 0 redirects)
                                                                                        v
                                                                     [ Operator's Licensed Provider / DWH ]
```

## Installation

### Homebrew (macOS & Linux)

```sh
brew install --cask salacoste/tap/threads-instagram-mcp-enrichment-byok
```

### Prebuilt Binaries (GitHub Releases)

Download signed multi-arch archives (`darwin`, `linux`, `windows` × `amd64`, `arm64`) with SHA-256 checksums, SPDX SBOMs, keyless Cosign signatures, and SLSA build provenance from [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp-enrichment-byok/releases).

### Container Image (GHCR)

Multi-arch (`linux/amd64`, `linux/arm64`) distroless non-root images are published to GitHub Container Registry and signed with Cosign:

```sh
docker pull ghcr.io/salacoste/threads-instagram-mcp-enrichment-byok:1.0.1
```

## 30-Second Quickstart (`mock` Adapter + `threads-instagram-mcp v1.6.0`)

Test the full `/v1` enrichment pipeline locally in 30 seconds with zero paid API keys:

```sh
# 1. Build the static binary
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
  -o ./bin/threads-instagram-mcp-enrichment-byok \
  ./cmd/threads-instagram-mcp-enrichment-byok

# 2. Start the sidecar with the built-in deterministic mock adapter
export EXAMPLE_BYOK_SIDECAR_KEY="EXAMPLE_LOCAL_BYOK_KEY"
./bin/threads-instagram-mcp-enrichment-byok serve \
  --listen=127.0.0.1:8787 \
  --adapter=mock \
  --api-key-env=EXAMPLE_BYOK_SIDECAR_KEY

# 3. In another terminal, verify the /v1 contract directly
curl -sS -X POST http://127.0.0.1:8787/v1/profile/lookup \
  -H "Authorization: Bearer ${EXAMPLE_BYOK_SIDECAR_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"platform":"instagram","handle":"example_creator"}'

# 4. Seal the same key into threads-instagram-mcp and enable intel.byok
printf '%s\n' "$EXAMPLE_BYOK_SIDECAR_KEY" | \
  threads-instagram-mcp intel byok set-key --key-stdin --principal=default

threads-instagram-mcp serve \
  --mode=local \
  --toolsets=threads.read,threads.write,media,accounts,ops,intel,intel.byok \
  --enable-intel-byok \
  --intel-byok-ack \
  --enrichment-provider-url=http://127.0.0.1:8787 \
  --enrichment-provider-allow-hosts=127.0.0.1 \
  --enrichment-provider-allow-loopback
```

## HTTP `/v1` Contract & OpenAPI

Full OpenAPI 3.1.0 schema: [`openapi/v1.yaml`](openapi/v1.yaml).

| Endpoint | Auth | Description |
|---|---|---|
| `GET /healthz` | None | Liveness probe (`{"status":"ok","adapter":"..."}`) |
| `GET /readyz` | None | Readiness probe (`{"status":"ready","adapter":"..."}`) |
| `POST /v1/profile/lookup` | Bearer | Returns normalized `EnrichedProfile` (`platform`, `handle`) |
| `POST /v1/posts/recent` | Bearer | Returns normalized `EnrichedPostsPage` (`platform`, `handle`, `limit`, `cursor`) |
| `POST /v1/topic/search` | Bearer | Returns normalized `EnrichedPostsPage` (`platform`, `query`, `limit`, `cursor`) |

### `serve` CLI Flags

- `--listen=127.0.0.1:8787` — Bind address.
- `--adapter=mock|modash|hypeauditor|apify|dwh` — Upstream adapter selection.
- `--api-key-env=VAR` — Read sidecar Bearer key from environment variable `VAR`.
- `--api-key-file=PATH` — Read sidecar Bearer key from a file.
- `--api-key-stdin` — Read sidecar Bearer key from standard input.
- `--allow-unauthenticated-loopback` — Explicitly permit unauthenticated traffic ONLY when `--listen` binds to loopback (`127.0.0.1`, `::1`, `localhost`).
- `--rate-limit-rps=10` — Per-IP token-bucket rate limit (requests/sec).
- `--tls-cert=PATH` / `--tls-key=PATH` — Optional native TLS 1.2+ listener.

> **Note:** Passing a raw `--api-key` CLI flag is hard-rejected with exit code `2` (without echoing the value) to prevent credential leakage into process tables.

## Adapter Reference

### 1. `mock`
Built-in deterministic fixture adapter for both `instagram` and `threads`. Requires zero environment variables and supports pagination cursors (`offset:<n>`).

### 2. `modash`
Commercial Modash Discovery & Report API adapter.

| Environment Variable | Required | Default | Description |
|---|---|---|---|
| `MODASH_API_KEY` | Yes | — | Modash API Bearer key (fails closed if unset) |
| `MODASH_BASE_URL` | No | `https://api.modash.io` | Override Modash API base URL (HTTPS required) |

### 3. `hypeauditor`
Commercial HypeAuditor Report API adapter (Instagram profile & recent posts; returns HTTP `501` on unsupported topic search or Threads queries).

| Environment Variable | Required | Default | Description |
|---|---|---|---|
| `HYPEAUDITOR_AUTH_ID` | Yes | — | HypeAuditor `X-Auth-Id` credential |
| `HYPEAUDITOR_API_TOKEN` | Yes | — | HypeAuditor `X-Auth-Token` credential |
| `HYPEAUDITOR_BASE_URL` | No | `https://hypeauditor.com/api/method` | Override HypeAuditor API base URL (HTTPS required) |

### 4. `apify`
Licensed Apify Actor API adapter. **Never hardcodes any unofficial scraper actor IDs** — operators explicitly specify their own licensed Actor IDs per operation. Unconfigured operations fail closed with HTTP `501`.

| Environment Variable | Required | Default | Description |
|---|---|---|---|
| `APIFY_API_TOKEN` | Yes | — | Apify API token (sent via `Authorization: Bearer`) |
| `APIFY_BASE_URL` | No | `https://api.apify.com` | Override Apify API base URL (HTTPS required) |
| `APIFY_PROFILE_ACTOR` | Per-op | — | Operator-licensed Actor ID for `/v1/profile/lookup` |
| `APIFY_POSTS_ACTOR` | Per-op | — | Operator-licensed Actor ID for `/v1/posts/recent` |
| `APIFY_TOPIC_ACTOR` | Per-op | — | Operator-licensed Actor ID for `/v1/topic/search` |

### 5. `dwh`
Generic internal Data Warehouse / REST API Gateway adapter for Snowflake, BigQuery, ClickHouse, or internal microservices.

| Environment Variable | Required | Default | Description |
|---|---|---|---|
| `DWH_BASE_URL` | Yes | — | HTTPS base URL of the internal gateway |
| `DWH_BEARER_TOKEN` | No | — | Optional Bearer token sent to the gateway |
| `DWH_PATH_PREFIX` | No | `""` | Optional path prefix (for example `/api`) |
| `DWH_PATH_STYLE` | No | `v1` | `v1` (`/v1/profile/lookup`, `/v1/posts/recent`, `/v1/topic/search`) or `short` (`/profile`, `/posts`, `/topic`) |
| `DWH_ALLOW_PRIVATE_NETWORK` | No | `false` | Set `true` to allow dialing private VPC IPs (still enforces HTTPS and 0 redirects) |

## Standalone MCP Server Mode

You can run `threads-instagram-mcp-enrichment-byok mcp` directly as an independent read-only stdio MCP server alongside `threads-instagram-mcp` in Claude Desktop, Cursor, or VS Code. It exposes 3 read-only tools (`byok_profile_lookup`, `byok_recent_posts`, `byok_topic_search`) tagged with `readOnlyHint: true`, `source: "byok_enrichment"`, and a mandatory `compliance_notice`.

### Claude Desktop / Cursor (`mcpServers`)

```json
{
  "mcpServers": {
    "byok-enrichment": {
      "command": "threads-instagram-mcp-enrichment-byok",
      "args": ["mcp", "--adapter=mock"],
      "env": {
        "MODASH_API_KEY": "EXAMPLE_MODASH_API_KEY"
      }
    }
  }
}
```

### VS Code (`.vscode/mcp.json`)

```json
{
  "servers": {
    "byok-enrichment": {
      "type": "stdio",
      "command": "threads-instagram-mcp-enrichment-byok",
      "args": ["mcp", "--adapter=mock"]
    }
  }
}
```

## Docker & Docker Compose

Pull the signed multi-arch distroless non-root image from GHCR (or build locally from source):

```sh
docker pull ghcr.io/salacoste/threads-instagram-mcp-enrichment-byok:1.0.1

# Or build locally from source:
docker build -t threads-instagram-mcp-enrichment-byok:1.0.1 .
```

Run the sidecar next to `ghcr.io/salacoste/threads-instagram-mcp:1.6.0` using [`docker-compose.yml`](docker-compose.yml):

```sh
export BYOK_SIDECAR_API_KEY="EXAMPLE_BYOK_SIDECAR_KEY"
printf '%s\n' "$BYOK_SIDECAR_API_KEY" | \
  docker compose run --rm -T threads-instagram-mcp \
  intel byok set-key --key-stdin --principal=default --db-path=/var/lib/threads-instagram-mcp/state.db

docker compose up -d
```

## Security & Compliance Disclaimer

- See [SECURITY.md](SECURITY.md) for the complete threat model, SSRF defenses, constant-time auth, and vulnerability reporting policy.
- Operators are solely responsible for ensuring that any commercial enrichment provider, Apify Actor, or internal data warehouse they connect complies with applicable data-protection laws (GDPR/CCPA), platform terms of service, and commercial license agreements.
- This project does not bundle, endorse, or operate any third-party data provider or unofficial scraper.

## License

MIT License — see [LICENSE](LICENSE).
