# syntax=docker/dockerfile:1
FROM debian:13-slim AS nat-download
WORKDIR /bundle
RUN apt-get update -o APT::Update::Error-Mode=any \
    && apt-get download slirp4netns libslirp0 \
    && mv slirp4netns_*.deb slirp4netns.deb \
    && mv libslirp0_*.deb libslirp0.deb

FROM scratch AS nat-packages
COPY --from=nat-download /bundle/ /bundle/

FROM golang:1.27.5-bookworm AS backend-build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY backend ./backend
COPY compute-engine ./compute-engine
COPY --from=nat-packages /bundle/*.deb ./compute-engine/nat-bundle/
COPY cluster-engine ./cluster-engine
COPY backup-engine ./backup-engine
COPY host-os/*.go ./host-os/
COPY host-os/rootfs/etc ./host-os/rootfs/etc
COPY host-os/rootfs/usr/lib/bbhyper/bbhyper-management-gateway ./host-os/rootfs/usr/lib/bbhyper/
COPY host-os/rootfs/usr/lib/systemd/system-generators/bbh-local-datastores ./host-os/rootfs/usr/lib/systemd/system-generators/
COPY container-engine ./container-engine
COPY network-engine ./network-engine
COPY storage-engine ./storage-engine
COPY update-engine ./update-engine
COPY migrations ./migrations
COPY docs/specifikation.md ./docs/specifikation.md
COPY packaging/build-update.sh ./packaging/build-update.sh
COPY packaging/send-update.py ./packaging/send-update.py
ARG BBHYPER_VERSION=0.1.0
RUN go test ./... \
    && CGO_ENABLED=0 go build -trimpath -o /build/bbhyper ./backend/cmd/bbhyper \
    && CGO_ENABLED=0 go build -trimpath -ldflags "-X main.version=$BBHYPER_VERSION" -o /build/bbhyper-agent ./backend/cmd/bbhyper-agent \
    && CGO_ENABLED=0 go build -trimpath -o /build/bbhyper-compute ./backend/cmd/bbhyper-compute \
    && CGO_ENABLED=0 go build -trimpath -o /build/bbhyper-release ./backend/cmd/bbhyper-release \
    && CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o /build/bbhyper-account-seed ./backend/cmd/bbhyper-account-seed \
    && CGO_ENABLED=0 go test -c -o /build/bbhyper-qemu.test ./compute-engine \
    && CGO_ENABLED=0 go test -c -o /build/bbhyper-offsite-restore.test ./backup-engine \
    && CGO_ENABLED=0 go test -c -o /build/bbhyper-media.test ./backend/media \
    && CGO_ENABLED=0 go test -c -o /build/bbhyper-console.test ./backend/api \
    && for binary in bbhyper bbhyper-agent bbhyper-compute bbhyper-release; do \
        go version -m -json "/build/$binary" > "/build/$binary.build.json"; \
       done

FROM scratch AS agent-artifact
COPY --from=backend-build /build/bbhyper-agent /bbhyper-agent

FROM agent-artifact AS agent-test
ENTRYPOINT ["/bbhyper-agent"]

FROM node:24-bookworm-slim AS frontend-build
WORKDIR /src
COPY frontend/package.json frontend/package-lock.json ./
RUN npm ci
COPY frontend/ ./
COPY INSTALLATION.md /INSTALLATION.md
RUN npm run build

FROM scratch AS appliance-artifacts
COPY --from=backend-build /build/ /
COPY --from=frontend-build /src/dist/ /web/

FROM alpine:3.24 AS api
RUN apk add --no-cache ca-certificates gpgv openssl tzdata && addgroup -g 10001 bbhyper && adduser -D -H -u 10001 -G bbhyper bbhyper
COPY --from=backend-build /build/bbhyper /usr/local/bin/bbhyper
COPY --from=backend-build /build/bbhyper-release /usr/lib/bbhyper/bbhyper-release
USER 10001:10001
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/bbhyper"]

FROM nginx:1.28-alpine AS web
COPY --from=frontend-build /src/dist/ /usr/share/nginx/html/
COPY deployment/nginx/web.conf /etc/nginx/conf.d/default.conf
COPY deployment/nginx/routes.conf /etc/nginx/bbhyper/routes.conf
COPY --chmod=0755 deployment/nginx/25-bbh-bootstrap.sh /docker-entrypoint.d/
EXPOSE 8443
