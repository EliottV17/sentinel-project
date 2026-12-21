# One builder compiles both binaries; the final stages are `api` and `worker`
# (compose.yaml selects them with `target:`). Keep the Go tag in step with go.mod.
FROM golang:1.26.12-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 go build -o /out/api ./cmd/api/ \
 && CGO_ENABLED=0 go build -o /out/worker ./cmd/worker/

FROM alpine:3.20 AS runtime

RUN apk add --no-cache ca-certificates tzdata \
 && adduser -D -H -u 10001 sentinel

# REST API. The entrypoint applies migrations and seeds before serving, like the
# former NestJS image; APP_ENV=production enables production CORS/secret checks.
FROM runtime AS api

ENV APP_ENV=production
ENV PORT=8000
WORKDIR /app

COPY --from=builder /out/api /usr/local/bin/api
COPY --chmod=755 docker-entrypoint.sh /usr/local/bin/docker-entrypoint.sh

USER sentinel
EXPOSE 8000

ENTRYPOINT ["docker-entrypoint.sh"]
CMD ["api", "serve"]

# Worker (the only checker). Last stage, so a plain `docker build ./backend` builds it.
FROM runtime AS worker

COPY --from=builder /out/worker /worker

USER sentinel

ENTRYPOINT ["/worker"]
