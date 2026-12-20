# Multi-stage build: zero third-party Go modules, compiles completely offline inside Docker
FROM golang:1.23-alpine AS builder

WORKDIR /src
COPY server/ ./

RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/zdrive .

FROM alpine:3.21

RUN apk add --no-cache tzdata && mkdir -p /data
ENV TZ=Asia/Shanghai

COPY --from=builder /out/zdrive /usr/local/bin/zdrive

EXPOSE 8080
VOLUME ["/data"]

HEALTHCHECK --interval=30s --timeout=3s --start-period=5s --retries=3 \
    CMD ["/usr/local/bin/zdrive", "-healthcheck"]

ENTRYPOINT ["/usr/local/bin/zdrive"]
