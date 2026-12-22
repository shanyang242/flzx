# Node agent image (pure FLZX agent + pre-installed realm).
# Run with --network host (and --cap-add NET_ADMIN for nftables traffic counters).
FROM alpine:3.25

ARG TARGETARCH
ARG VERSION=dev
ARG REALM_VERSION=2.9.6

RUN apk upgrade --no-cache \
  && apk add --no-cache ca-certificates tzdata nftables \
  && for role in flzx-agent flzx-realm flzx-meter; do addgroup -S "$role" && adduser -S -D -H -G "$role" -s /sbin/nologin "$role" || exit 1; done \
  && apk add --no-cache --virtual .fetch-deps curl \
  && case "${TARGETARCH}" in \
       amd64) REALM_ARCH="x86_64-unknown-linux-musl"; REALM_SHA256="b1cc335547bea8bb2a88178bef12ec7f2363e36200e7ea1d4e1e67627929bf65" ;; \
       arm64) REALM_ARCH="aarch64-unknown-linux-musl"; REALM_SHA256="f4c0318dd86854da483dcb7645b4f39cae2cc3f91c688fef969d53220b949488" ;; \
       *) echo "Unsupported TARGETARCH: ${TARGETARCH}" >&2; exit 1 ;; \
     esac \
  && mkdir -p /usr/local/share/flzx-agent \
  && curl --proto '=https' --proto-redir '=https' -fsSL "https://github.com/zhboner/realm/releases/download/v${REALM_VERSION}/realm-${REALM_ARCH}.tar.gz" -o /tmp/realm.tar.gz \
  && echo "${REALM_SHA256}  /tmp/realm.tar.gz" | sha256sum -c - \
  && tar -xzf /tmp/realm.tar.gz -C /usr/local/share/flzx-agent realm \
  && chmod 755 /usr/local/share/flzx-agent/realm \
  && echo "${REALM_VERSION}" > /usr/local/share/flzx-agent/realm.version \
  && rm -f /tmp/realm.tar.gz \
  && apk del .fetch-deps

# Artifacts lose the exec bit on upload.
COPY --chmod=755 flzx-agent-${TARGETARCH} /usr/local/bin/flzx-agent
COPY --chmod=755 entrypoint.sh /usr/local/bin/flzx-agent-entrypoint

ENV FLZX_AGENT_CONTAINER=1 \
    FLZX_AGENT_IMAGE_VERSION=${VERSION}

VOLUME /etc/flzx-agent
WORKDIR /etc/flzx-agent
ENTRYPOINT ["/usr/local/bin/flzx-agent-entrypoint"]
