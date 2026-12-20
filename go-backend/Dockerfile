# Built from the repository root: docker build -f go-backend/Dockerfile .
# Files sent to the build are listed in Dockerfile.dockerignore.

FROM --platform=$BUILDPLATFORM golang:1.27.5-bookworm AS builder
WORKDIR /src

COPY go-backend/go.mod go-backend/go.sum ./
RUN go mod download

COPY go-backend/ ./
ARG TARGETOS
ARG TARGETARCH
# owner/repo whose releases the panel installs nodes from.
ARG GITHUB_REPO
ARG RELEASE_VERSION
ARG INSTALL_SCRIPT_SHA256
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} env ${TARGETARCH:+GOARCH=${TARGETARCH}} go build -ldflags="-s -w ${GITHUB_REPO:+-X 'go-backend/internal/http/handler.githubRepo=${GITHUB_REPO}'} ${RELEASE_VERSION:+-X 'go-backend/internal/http/handler.pinnedReleaseVersion=${RELEASE_VERSION}'} ${INSTALL_SCRIPT_SHA256:+-X 'go-backend/internal/http/handler.pinnedInstallScriptSHA256=${INSTALL_SCRIPT_SHA256}'}" -o /out/paneld ./cmd/paneld

FROM debian:trixie-slim
WORKDIR /app
RUN apt-get update \
  && apt-get upgrade -y --no-install-recommends \
  && apt-get install -y --no-install-recommends ca-certificates wget \
  && rm -rf /var/lib/apt/lists/*
COPY --from=builder /out/paneld /app/paneld

ENV SERVER_ADDR=:6365
EXPOSE 6365
ENTRYPOINT ["/app/paneld"]
