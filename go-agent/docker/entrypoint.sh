#!/bin/sh
# Runs the agent from the data volume so the panel's one-click upgrade
# survives restarts. A newly pulled image (different version) puts its own
# binary back in place and seeds the bundled realm binary.
set -e

DATA_DIR=${FLZX_AGENT_DATA_DIR:-/etc/flzx-agent}
AGENT_NAME=flzx-agent
BIN="$DATA_DIR/$AGENT_NAME"
IMAGE_VERSION=${FLZX_AGENT_IMAGE_VERSION:-dev}
MARK="$DATA_DIR/.image_version"

mkdir -p "$DATA_DIR"
cd "$DATA_DIR"

if [ ! -x "$BIN" ] || [ "$(cat "$MARK" 2>/dev/null)" != "$IMAGE_VERSION" ]; then
  cp /usr/local/bin/flzx-agent "$BIN.new"
  chmod 755 "$BIN.new"
  mv "$BIN.new" "$BIN"
  echo "$IMAGE_VERSION" > "$MARK"
fi

# Seed pre-installed realm into the data volume unless this agent was uninstalled.
if [ ! -f "$DATA_DIR/.uninstalled" ] && [ -x /usr/local/share/flzx-agent/realm ] && [ -f /usr/local/share/flzx-agent/realm.version ]; then
  REALM_VERSION=$(cat /usr/local/share/flzx-agent/realm.version)
  REALM_DIR="$DATA_DIR/kernels/realm/bin/$REALM_VERSION"
  REALM_BIN="$REALM_DIR/realm"
  if [ ! -x "$REALM_BIN" ]; then
    mkdir -p "$REALM_DIR"
    cp /usr/local/share/flzx-agent/realm "$REALM_BIN.new"
    chmod 755 "$REALM_BIN.new"
    mv "$REALM_BIN.new" "$REALM_BIN"
  fi
fi

# Crashing helpers (nft, realm) would otherwise write core files into the
# data directory on hosts with a relative core_pattern.
ulimit -c 0

exec "$BIN" "$@"
