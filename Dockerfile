# syntax=docker/dockerfile:1

# Builds everything without Go or Node on the machine:
#
#   docker build --target dist -o dist .                  both binaries
#   docker build --target dev -t steckwerk-dev .          tools for development

FROM node:24-bookworm-slim AS node

# --- Development: Go, Node and buf in one place --------------------------------
FROM golang:1.27 AS dev
COPY --from=node /usr/local/bin/node /usr/local/bin/node
COPY --from=node /usr/local/lib/node_modules /usr/local/lib/node_modules
RUN ln -s ../lib/node_modules/npm/bin/npm-cli.js /usr/local/bin/npm \
 && go install github.com/bufbuild/buf/cmd/buf@v1.76.0
WORKDIR /src

# --- Web app: static SvelteKit build -------------------------------------------
FROM node AS webui
WORKDIR /src/webui
COPY webui/package.json webui/package-lock.json ./
RUN --mount=type=cache,target=/root/.npm npm ci
COPY webui/ ./
RUN npm run build

# --- Binaries: static, with the web app embedded -------------------------------
FROM golang:1.27 AS build
ARG VERSION=dev
ENV CGO_ENABLED=0 GOOS=linux
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/go/pkg/mod go mod download
COPY . .
COPY --from=webui /src/webui/build/ internal/webui/dist/
RUN --mount=type=cache,target=/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    set -e; L="-s -w -X code.jeanavril.com/jean/steckwerk/internal/version.Version=$VERSION"; \
    GOARCH=amd64 go build -trimpath -ldflags="$L" -o /out/steckwerk-amd64 ./cmd/steckwerk; \
    GOARCH=arm GOARM=6 go build -trimpath -ldflags="$L" -o /out/steckwerk-armv6 ./cmd/steckwerk

FROM scratch AS dist
COPY --from=build /out/ /
