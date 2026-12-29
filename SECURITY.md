# Security Policy

## Architectural Guarantees

`threads-instagram-mcp-enrichment-byok` is an isolated, out-of-core companion service designed to keep Meta OAuth tokens completely unreachable from external enrichment providers:

1. **Meta-Credential Isolation:** This service never receives, stores, or accesses Meta OAuth access tokens, refresh tokens, or Meta Ad Library tokens. When deployed as a sidecar behind `threads-instagram-mcp`, the core server authenticates exclusively using a dedicated BYOK bearer key sealed under `vault:intel.byok.<principal>`.
2. **Fail-Closed Authentication:** The HTTP `/v1` sidecar refuses to start without a bearer API key (`--api-key-env`, `--api-key-file`, or `--api-key-stdin`) unless `--allow-unauthenticated-loopback` is explicitly passed AND the listen address resolves to loopback (`127.0.0.1`, `::1`, or `localhost`). Passing raw `--api-key` on the command line is hard-rejected with exit code `2` without echoing the value.
3. **Constant-Time Auth & Zero Secret Logging:** Bearer tokens are validated using `crypto/subtle.ConstantTimeCompare`. Upstream adapter credentials are scrubbed via `adapters.RedactSecrets` before error formatting and never logged.
4. **Outbound SSRF Defense:** Upstream adapter HTTP calls enforce `https://`, disable redirects (`MaxRedirects: 0`), bound upstream responses to `<= 4 MiB`, disable ambient proxy hijacking, and block loopback, link-local, CGNAT, and cloud metadata IPs at dial time.
5. **Bounded Contract Surfaces:** Inbound `/v1` JSON bodies are capped at `64 KiB`, outbound `/v1` responses are verified to remain `<= 2 MiB` (matching `threads-instagram-mcp`'s `netguard` ceiling), and per-IP token-bucket rate limiting is enabled by default.
6. **Zero Third-Party Go Dependencies:** Built solely on the Go standard library (`CGO_ENABLED=0` static binary, distroless non-root container image) to minimize supply-chain risk.

## Reporting a Vulnerability

Please report security issues privately using GitHub Security Advisories on this repository rather than opening a public issue. Include:

- Affected version / commit SHA
- Reproduction steps or proof-of-concept payload
- Impact assessment (auth bypass, SSRF, secret disclosure, DoS, etc.)

We aim to acknowledge reports within 72 hours and publish a fix promptly.
