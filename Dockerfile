# syntax=docker/dockerfile:1

FROM golang:1.27.5-alpine AS builder

WORKDIR /src

COPY go.mod ./
COPY cmd ./cmd
COPY internal ./internal

ARG VERSION=1.0.0
ARG COMMIT=unknown

RUN CGO_ENABLED=0 GOOS=linux go build \
    -trimpath \
    -ldflags="-s -w -X main.version=${VERSION} -X main.commit=${COMMIT}" \
    -o /out/threads-instagram-mcp-enrichment-byok \
    ./cmd/threads-instagram-mcp-enrichment-byok

FROM gcr.io/distroless/static-debian12:nonroot

USER nonroot:nonroot

COPY --from=builder /out/threads-instagram-mcp-enrichment-byok /usr/local/bin/threads-instagram-mcp-enrichment-byok

EXPOSE 8787

ENTRYPOINT ["/usr/local/bin/threads-instagram-mcp-enrichment-byok"]
CMD ["serve", "--listen=0.0.0.0:8787", "--adapter=mock", "--api-key-env=BYOK_SIDECAR_API_KEY"]
