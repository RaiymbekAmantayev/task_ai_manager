# syntax=docker/dockerfile:1

# ---- dashboard ----
FROM node:22-alpine AS web
WORKDIR /web
COPY web/dashboard/package.json web/dashboard/package-lock.json ./
RUN npm ci --no-audit --no-fund
COPY web/dashboard/ ./
RUN npm run build

# ---- server ----
FROM golang:1.27-alpine AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY migrations ./migrations
ARG VERSION=dev
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/server ./cmd/server
# data dir owned by the nonroot user (uid 65532), so the named volume inherits it
RUN mkdir -p /out/data && chown 65532:65532 /out/data

# ---- runtime ----
# Alpine rather than distroless: repository analysis runs the git binary.
FROM alpine:3.22
RUN apk add --no-cache git ca-certificates tzdata \
 && addgroup -S -g 65532 nonroot \
 && adduser -S -D -u 65532 -G nonroot -h /home/nonroot nonroot
COPY --from=build /out/server /app/server
COPY --from=web /web/dist /app/static
COPY --from=build --chown=65532:65532 /out/data /data
ENV STATIC_DIR=/app/static \
    DATA_DIR=/data \
    HOME=/home/nonroot \
    HTTP_ADDR=:8080
USER 65532:65532
EXPOSE 8080
ENTRYPOINT ["/app/server"]
CMD ["serve"]
