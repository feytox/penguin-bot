FROM golang:1.27-alpine AS builder

WORKDIR /src

COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/penguin-server ./cmd/server

FROM alpine:3.21

RUN apk add --no-cache ca-certificates \
    && adduser -D -u 10001 penguin \
    && mkdir -p /data \
    && chown penguin:penguin /data

COPY --from=builder /out/penguin-server /usr/local/bin/penguin-server

USER penguin
WORKDIR /data

EXPOSE 8443

ENTRYPOINT ["/usr/local/bin/penguin-server"]
