#!/usr/bin/env bash
# Run the real installer's backup and rollback paths without root or a service manager.
set -eo pipefail
root=$(cd "$(dirname "$0")/.." && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# Load the installer through its exit option. Never inherit an install request.
set --
SERVER_ADDR= SECRET= FLZX_KEEP_CONFIG=0
AGENT_ETC_ROOT="$work/etc"
SERVICE_MANAGER=systemd
source "$root/install.sh" <<<3 >/dev/null
[[ $INSTALL_DIR == "$work/etc/flzx-agent" ]]
set -u

chown() { :; }
nft() { :; }
ensure_service_accounts() { :; }
ensure_download_url_initialized() { :; }
install_realm_binary() { :; }
stage_agent_binary() { printf '#!/bin/sh\necho candidate\n' > "$1"; }
systemctl() {
  case "$1" in
    is-active) test -f "$work/active" ;;
    stop) rm -f "$work/active" ;;
    daemon-reload|enable) : ;;
    start)
      if cmp -s "$work/original" "$INSTALL_DIR/flzx-agent"; then
        touch "$work/active"
        return
      fi
      # First boot migrates only absent directories, then fails to start.
      for state in realm-state meter-state; do
        if [[ ! -d "$INSTALL_DIR/$state" ]]; then
          mkdir "$INSTALL_DIR/$state"
          echo partial > "$INSTALL_DIR/$state/value"
        fi
      done
      return 1 ;;
    *) echo "unexpected systemctl $*" >&2; exit 1 ;;
  esac
}

mkdir -p "$INSTALL_DIR" "$(dirname "$AGENT_SYSTEMD_SERVICE_FILE")"
echo old-agent > "$work/original"
cp "$work/original" "$INSTALL_DIR/flzx-agent"
echo identity > "$INSTALL_DIR/config.json"
echo original-unit > "$AGENT_SYSTEMD_SERVICE_FILE"
touch "$work/active"

check_rollback() {
  if FLZX_KEEP_CONFIG=1 install_agent; then
    echo "unexpected upgrade success" >&2
    exit 1
  fi
  test -f "$work/active"
  cmp "$work/original" "$INSTALL_DIR/flzx-agent"
  grep -qx identity "$INSTALL_DIR/config.json"
  grep -qx original-unit "$AGENT_SYSTEMD_SERVICE_FILE"
}

check_rollback
for state in realm-state meter-state; do
  test ! -e "$INSTALL_DIR/$state"
  grep -qx partial "$INSTALL_DIR"/.failed-migration.*/"$state/value"
done

# A subsequent upgrade must retain state which already existed.
mkdir "$INSTALL_DIR/meter-state"
echo original-epoch > "$INSTALL_DIR/meter-state/value"
check_rollback
test ! -e "$INSTALL_DIR/realm-state"
grep -qx original-epoch "$INSTALL_DIR/meter-state/value"
echo "Agent rollback checks passed"
