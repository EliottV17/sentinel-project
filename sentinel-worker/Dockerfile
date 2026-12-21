FROM golang:1.26.10-alpine AS builder

WORKDIR /app
COPY go.mod go.sum ./
RUN go mod download

COPY cmd ./cmd
COPY internal ./internal

RUN CGO_ENABLED=0 go build -o worker ./cmd/worker/

FROM alpine:3.20

RUN apk add --no-cache ca-certificates tzdata
COPY --from=builder /app/worker /worker

ENTRYPOINT ["/worker"]
