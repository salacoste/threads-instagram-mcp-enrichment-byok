# threads-instagram-mcp-enrichment-byok

**BYOK-сайдкар внешнего обогащения данных и автономный MCP-сервер на чистом Go без внешних зависимостей**, реализующий нейтральный HTTP JSON-контракт `/v1` для [`threads-instagram-mcp`](https://github.com/salacoste/threads-instagram-mcp) (`v1.6.0+`).

- **100% стандартная библиотека Go (`CGO_ENABLED=0`)** — компактный статический бинарник, ноль сторонних зависимостей.
- **5 подключаемых адаптеров** — `mock`, `modash`, `hypeauditor`, `apify` и `dwh` (REST-шлюзы Snowflake / BigQuery / ClickHouse).
- **Два режима развёртывания** — защищённый HTTP(S) `/v1` сайдкар для `threads-instagram-mcp` (`intel_byok_enrich`) ИЛИ автономный read-only stdio MCP-сервер (подкоманда `mcp`).
- **Структурная изоляция токенов Meta** — нулевой доступ к Meta OAuth-токенам, refresh-токенам и токенам Meta Ad Library.

> English documentation: [README.md](README.md)

## Архитектура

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

## Установка

### Homebrew (macOS и Linux)

```sh
brew install --cask salacoste/tap/threads-instagram-mcp-enrichment-byok
```

### Готовые бинарники (GitHub Releases)

Скачайте подписанные мультиархитектурные архивы (`darwin`, `linux`, `windows` × `amd64`, `arm64`) с контрольными суммами SHA-256, SPDX SBOM, бесключевыми подписями Cosign и SLSA build provenance на странице [GitHub Releases](https://github.com/salacoste/threads-instagram-mcp-enrichment-byok/releases).

### Контейнерный образ (GHCR)

Мультиархитектурные (`linux/amd64`, `linux/arm64`) distroless non-root образы публикуются в GitHub Container Registry и подписываются через Cosign:

```sh
docker pull ghcr.io/salacoste/threads-instagram-mcp-enrichment-byok:1.0.1
```

## Быстрый старт за 30 секунд (адаптер `mock` + `threads-instagram-mcp v1.6.0`)

Проверьте весь конвейер `/v1` локально за 30 секунд без платных API-ключей:

```sh
# 1. Соберите статический бинарник
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" \
  -o ./bin/threads-instagram-mcp-enrichment-byok \
  ./cmd/threads-instagram-mcp-enrichment-byok

# 2. Запустите сайдкар со встроенным детерминированным адаптером mock
export EXAMPLE_BYOK_SIDECAR_KEY="EXAMPLE_LOCAL_BYOK_KEY"
./bin/threads-instagram-mcp-enrichment-byok serve \
  --listen=127.0.0.1:8787 \
  --adapter=mock \
  --api-key-env=EXAMPLE_BYOK_SIDECAR_KEY

# 3. В другом терминале проверьте контракт /v1 напрямую
curl -sS -X POST http://127.0.0.1:8787/v1/profile/lookup \
  -H "Authorization: Bearer ${EXAMPLE_BYOK_SIDECAR_KEY}" \
  -H "Content-Type: application/json" \
  -d '{"platform":"instagram","handle":"example_creator"}'

# 4. Сохраните ключ в зашифрованное хранилище threads-instagram-mcp и включите intel.byok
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

## Контракт HTTP `/v1` и OpenAPI

Полная спецификация OpenAPI 3.1.0: [`openapi/v1.yaml`](openapi/v1.yaml).

| Эндпоинт | Авторизация | Описание |
|---|---|---|
| `GET /healthz` | Нет | Liveness-проба (`{"status":"ok","adapter":"..."}`) |
| `GET /readyz` | Нет | Readiness-проба (`{"status":"ready","adapter":"..."}`) |
| `POST /v1/profile/lookup` | Bearer | Возвращает нормализованный `EnrichedProfile` (`platform`, `handle`) |
| `POST /v1/posts/recent` | Bearer | Возвращает нормализованный `EnrichedPostsPage` (`platform`, `handle`, `limit`, `cursor`) |
| `POST /v1/topic/search` | Bearer | Возвращает нормализованный `EnrichedPostsPage` (`platform`, `query`, `limit`, `cursor`) |

### Флаги команды `serve`

- `--listen=127.0.0.1:8787` — Адрес прослушивания.
- `--adapter=mock|modash|hypeauditor|apify|dwh` — Выбор адаптера поставщика данных.
- `--api-key-env=VAR` — Чтение Bearer-ключа сайдкара из переменной окружения `VAR`.
- `--api-key-file=PATH` — Чтение Bearer-ключа сайдкара из файла.
- `--api-key-stdin` — Чтение Bearer-ключа сайдкара из стандартного ввода (`stdin`).
- `--allow-unauthenticated-loopback` — Явное разрешение запросов без авторизации ТОЛЬКО на loopback-адресе (`127.0.0.1`, `::1`, `localhost`).
- `--rate-limit-rps=10` — Ограничение частоты запросов по IP (запросов/сек).
- `--tls-cert=PATH` / `--tls-key=PATH` — Опциональный нативный TLS 1.2+.

> **Важно:** передача сырого флага `--api-key` в аргументах CLI жёстко отклоняется с кодом возврата `2` (без вывода значения в stderr), чтобы исключить утечку ключа через таблицу процессов.

## Справочник адаптеров

### 1. `mock`
Встроенный детерминированный адаптер фикстур для `instagram` и `threads`. Не требует переменных окружения и поддерживает курсорную пагинацию (`offset:<n>`).

### 2. `modash`
Адаптер для коммерческого Modash Discovery & Report API.

| Переменная окружения | Обязательна | По умолчанию | Описание |
|---|---|---|---|
| `MODASH_API_KEY` | Да | — | Bearer-ключ Modash API (отказ при запуске без ключа) |
| `MODASH_BASE_URL` | Нет | `https://api.modash.io` | Переопределение базового URL Modash API (требуется HTTPS) |

### 3. `hypeauditor`
Адаптер для коммерческого HypeAuditor Report API (профиль и последние публикации Instagram; возвращает HTTP `501` для неподдерживаемого поиска по темам и запросов Threads).

| Переменная окружения | Обязательна | По умолчанию | Описание |
|---|---|---|---|
| `HYPEAUDITOR_AUTH_ID` | Да | — | Идентификатор `X-Auth-Id` HypeAuditor |
| `HYPEAUDITOR_API_TOKEN` | Да | — | Токен `X-Auth-Token` HypeAuditor |
| `HYPEAUDITOR_BASE_URL` | Нет | `https://hypeauditor.com/api/method` | Переопределение базового URL HypeAuditor (требуется HTTPS) |

### 4. `apify`
Адаптер для лицензированного Apify Actor API. **Никогда не содержит зашитых ID неофициальных скраперов** — оператор явно задаёт ID собственных лицензированных акторов. Ненастроенные операции возвращают HTTP `501`.

| Переменная окружения | Обязательна | По умолчанию | Описание |
|---|---|---|---|
| `APIFY_API_TOKEN` | Да | — | API-токен Apify (передаётся в `Authorization: Bearer`) |
| `APIFY_BASE_URL` | Нет | `https://api.apify.com` | Переопределение базового URL Apify (требуется HTTPS) |
| `APIFY_PROFILE_ACTOR` | По операции | — | ID лицензированного актора для `/v1/profile/lookup` |
| `APIFY_POSTS_ACTOR` | По операции | — | ID лицензированного актора для `/v1/posts/recent` |
| `APIFY_TOPIC_ACTOR` | По операции | — | ID лицензированного актора для `/v1/topic/search` |

### 5. `dwh`
Универсальный адаптер для внутренних хранилищ данных (Data Warehouse) и REST API-шлюзов (Snowflake, BigQuery, ClickHouse и внутренние микросервисы).

| Переменная окружения | Обязательна | По умолчанию | Описание |
|---|---|---|---|
| `DWH_BASE_URL` | Да | — | Базовый HTTPS URL внутреннего шлюза |
| `DWH_BEARER_TOKEN` | Нет | — | Опциональный Bearer-токен для авторизации в шлюзе |
| `DWH_PATH_PREFIX` | Нет | `""` | Опциональный префикс пути (например, `/api`) |
| `DWH_PATH_STYLE` | Нет | `v1` | `v1` (`/v1/profile/lookup`, `/v1/posts/recent`, `/v1/topic/search`) или `short` (`/profile`, `/posts`, `/topic`) |
| `DWH_ALLOW_PRIVATE_NETWORK` | Нет | `false` | Установите `true` для обращений к приватным VPC IP (HTTPS и запрет редиректов сохраняются) |

## Режим автономного MCP-сервера

Команда `threads-instagram-mcp-enrichment-byok mcp` запускает независимый read-only stdio MCP-сервер рядом с `threads-instagram-mcp` в Claude Desktop, Cursor или VS Code. Сервер предоставляет 3 read-only инструмента (`byok_profile_lookup`, `byok_recent_posts`, `byok_topic_search`) с аннотацией `readOnlyHint: true`, меткой `source: "byok_enrichment"` и обязательным `compliance_notice`.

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

## Docker и Docker Compose

Скачайте подписанный мультиархитектурный distroless non-root образ из GHCR (или соберите локально из исходников):

```sh
docker pull ghcr.io/salacoste/threads-instagram-mcp-enrichment-byok:1.0.1

# Или соберите локально из исходников:
docker build -t threads-instagram-mcp-enrichment-byok:1.0.1 .
```

Запуск сайдкара рядом с `ghcr.io/salacoste/threads-instagram-mcp:1.6.0` через [`docker-compose.yml`](docker-compose.yml):

```sh
export BYOK_SIDECAR_API_KEY="EXAMPLE_BYOK_SIDECAR_KEY"
printf '%s\n' "$BYOK_SIDECAR_API_KEY" | \
  docker compose run --rm -T threads-instagram-mcp \
  intel byok set-key --key-stdin --principal=default --db-path=/var/lib/threads-instagram-mcp/state.db

docker compose up -d
```

## Безопасность и отказ от ответственности

- Подробная модель угроз, защита от SSRF, constant-time авторизация и порядок раскрытия уязвимостей описаны в [SECURITY.md](SECURITY.md).
- Оператор несёт полную ответственность за соответствие любого подключаемого коммерческого провайдера, актора Apify или внутреннего DWH требованиям законодательства о защите данных (GDPR/CCPA), правилам платформ и коммерческим лицензиям.
- Данный проект не включает, не продвигает и не эксплуатирует сторонних поставщиков данных или неофициальные скраперы.

## Лицензия

MIT License — см. [LICENSE](LICENSE).
