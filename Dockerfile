# syntax=docker/dockerfile:1
# One image for server, runner and CLI. The UI is built and embedded.

FROM docker.io/library/node:24-alpine AS web
WORKDIR /src
RUN corepack enable
COPY web/package.json web/pnpm-lock.yaml web/pnpm-workspace.yaml web/
RUN cd web && pnpm install --frozen-lockfile
COPY web/ web/
COPY gen/ts/ gen/ts/
RUN mkdir -p internal/webui/dist && cd web && pnpm build

FROM docker.io/library/golang:1.26-alpine AS build
WORKDIR /src
ARG VERSION=dev
COPY go.mod go.sum ./
RUN go mod download
COPY . .
COPY --from=web /src/internal/webui/dist/ internal/webui/dist/
RUN CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=${VERSION}" -o /out/bloomery ./cmd/bloomery

FROM docker.io/library/alpine:3.22
LABEL org.opencontainers.image.licenses="Apache-2.0" \
      org.opencontainers.image.source="https://github.com/duongbinh2k1/bloomery"
# git: workspaces and merges; python3: the demo's tests in a process
# sandbox; docker-cli: only when the runner uses the docker sandbox.
RUN apk add --no-cache ca-certificates git python3 docker-cli \
 && adduser -D -u 10001 bloomery
COPY --from=build /out/bloomery /usr/local/bin/bloomery
COPY LICENSE /usr/share/licenses/bloomery/LICENSE
USER bloomery
WORKDIR /home/bloomery
ENTRYPOINT ["bloomery"]
CMD ["--help"]
