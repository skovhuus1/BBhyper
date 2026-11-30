# syntax=docker/dockerfile:1
FROM golang:1.27.4-bookworm AS backend-build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY backend ./backend
COPY migrations ./migrations
COPY docs/specifikation.md ./docs/specifikation.md
RUN go test ./... && CGO_ENABLED=0 go build -trimpath -o /build/bbhyper ./backend/cmd/bbhyper

FROM node:24-bookworm-slim AS frontend-build
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
RUN npm run build

FROM alpine:3.24 AS api
RUN apk add --no-cache ca-certificates && addgroup -g 10001 bbhyper && adduser -D -H -u 10001 -G bbhyper bbhyper
COPY --from=backend-build /build/bbhyper /usr/local/bin/bbhyper
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/bbhyper"]

FROM nginx:1.28-alpine AS web
COPY --from=frontend-build /src/dist/ /usr/share/nginx/html/
COPY deployment/nginx/web.conf /etc/nginx/conf.d/default.conf
COPY deployment/nginx/routes.conf /etc/nginx/bbhyper/routes.conf
EXPOSE 8443
