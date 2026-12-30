# syntax=docker/dockerfile:1
FROM --platform=$BUILDPLATFORM node:24-alpine AS web
WORKDIR /src/web
RUN npm install -g pnpm@10.28.0
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml ./
RUN pnpm install --frozen-lockfile
COPY web/ ./
RUN pnpm build

FROM --platform=$BUILDPLATFORM golang:1.27-alpine AS build
ARG TARGETOS TARGETARCH VERSION=dev
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/web/dist ./web/dist
RUN CGO_ENABLED=0 GOOS=$TARGETOS GOARCH=$TARGETARCH go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o /out/nexora ./cmd/nexora \
 && mkdir -p /out/data /out/run

# restic copie et chiffre les volumes. Son empreinte est vérifiée.
FROM --platform=$BUILDPLATFORM alpine:3.23 AS restic
ARG TARGETARCH RESTIC=0.20.0
RUN case "$TARGETARCH" in \
      amd64) sum=0ccd9fa7885074a24603b051e01bf9bd8b5e45d6a1791e9d9887e9e9372107f7 ;; \
      arm64) sum=1188daded239bccb5952a01d2ad33e77a0d3dc34f9d9fc1e7fdda618d44938ef ;; \
      *) echo "architecture non prévue : $TARGETARCH" >&2; exit 1 ;; \
    esac \
 && wget -qO /restic.bz2 "https://github.com/restic/restic/releases/download/v$RESTIC/restic_${RESTIC}_linux_$TARGETARCH.bz2" \
 && echo "$sum  /restic.bz2" | sha256sum -c - \
 && bunzip2 /restic.bz2 && chmod 0555 /restic \
 && wget -qO /restic.LICENSE "https://raw.githubusercontent.com/restic/restic/v$RESTIC/LICENSE"

# Docker Compose applique les changements faits à un fichier Compose.
FROM --platform=$BUILDPLATFORM alpine:3.23 AS compose
ARG TARGETARCH COMPOSE=5.8.1
RUN case "$TARGETARCH" in \
      amd64) name=x86_64 sum=cf2713394ca63900da5d00e0be12045634cea93a504e1ab2f2ae24eed7f2d359 ;; \
      arm64) name=aarch64 sum=e169103deb35aa6633a78eca0a2a0658275d573dd689a33c839c71badfa00cce ;; \
      *) echo "architecture non prévue : $TARGETARCH" >&2; exit 1 ;; \
    esac \
 && wget -qO /docker-compose "https://github.com/docker/compose/releases/download/v$COMPOSE/docker-compose-linux-$name" \
 && echo "$sum  /docker-compose" | sha256sum -c - \
 && chmod 0555 /docker-compose \
 && wget -qO /docker-compose.LICENSE "https://raw.githubusercontent.com/docker/compose/v$COMPOSE/LICENSE"

FROM scratch
LABEL org.opencontainers.image.source="https://github.com/LeoMa33/nexora"
COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/
COPY --from=build /out/nexora /nexora
COPY --from=restic /restic /restic.LICENSE /
COPY --from=compose /docker-compose /docker-compose.LICENSE /
COPY --from=build --chown=10001:10001 /out/data /var/lib/nexora
COPY --from=build --chown=10001:10001 /out/run /run/nexora
COPY --from=build --chown=10001:10001 /out/run /run/nexora-local
COPY --from=build --chown=10001:10001 /out/run /run/nexora-sortie
ENTRYPOINT ["/nexora"]
