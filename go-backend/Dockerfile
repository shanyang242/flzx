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
ARG AGENT_RELEASE=${RELEASE_VERSION}
ARG INSTALL_SCRIPT_SHA256
RUN CGO_ENABLED=0 GOOS=${TARGETOS:-linux} env ${TARGETARCH:+GOARCH=${TARGETARCH}} go build -ldflags="-s -w ${GITHUB_REPO:+-X 'go-backend/internal/http/handler.githubRepo=${GITHUB_REPO}'} ${AGENT_RELEASE:+-X 'go-backend/internal/http/handler.pinnedReleaseVersion=${AGENT_RELEASE}'} ${INSTALL_SCRIPT_SHA256:+-X 'go-backend/internal/http/handler.pinnedInstallScriptSHA256=${INSTALL_SCRIPT_SHA256}'}" -o /out/paneld ./cmd/paneld

FROM alpine:3.25
WORKDIR /app
RUN apk upgrade --no-cache && apk add --no-cache ca-certificates tzdata
COPY --chmod=755 go-backend/health-wget.sh /usr/local/bin/wget
COPY --from=builder /out/paneld /app/paneld

ENV SERVER_ADDR=:6365
EXPOSE 6365
ENTRYPOINT ["/app/paneld"]
