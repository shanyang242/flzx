#!/bin/sh
# shellcheck shell=bash

# Alpine 默认不带 Bash。先用系统自带的 /bin/sh 安装/切换到 Bash，
# 后续主体继续使用 Bash 语法，避免要求用户手动准备运行环境。
if [ -z "${BASH_VERSION:-}" ]; then
  if command -v bash >/dev/null 2>&1; then
    exec bash "$0" "$@"
  fi

  if [ -f /etc/alpine-release ] && command -v apk >/dev/null 2>&1; then
    if [ "$(id -u)" -eq 0 ]; then
      apk add --no-cache bash
    elif command -v sudo >/dev/null 2>&1; then
      sudo apk add --no-cache bash
    elif command -v doas >/dev/null 2>&1; then
      doas apk add --no-cache bash
    else
      echo "❌ Alpine 安装需要 root 权限，或已配置 sudo/doas。" >&2
      exit 1
    fi

    exec bash "$0" "$@"
  fi

  echo "❌ 此安装脚本需要 Bash。" >&2
  exit 1
fi

# GitHub repo used for release downloads
REPO="shanyang242/flzx"

# 固定版本号（Release 构建时自动填充，留空则获取最新版）
PINNED_VERSION=""
# 固定二进制 SHA-256 摘要（Release 构建时自动填充，防止镜像或传输篡改）
PINNED_SHA256_AMD64=""
PINNED_SHA256_ARM64=""
# A change to the installed units, accounts or Realm ABI that requires a
# manual install must also change this compatibility marker.
UPDATE_PROTOCOL="1"

# 获取系统架构
get_architecture() {
  case "$(uname -m)" in
    x86_64) echo amd64 ;;
    aarch64|arm64) echo arm64 ;;
    *) echo "❌ 仅支持 Linux AMD64 和 ARM64。" >&2; return 1 ;;
  esac
}

resolve_agent_installation() {
  local etc_root="${AGENT_ETC_ROOT:-/etc}"
  AGENT_NAME="flzx-agent"
  UPDATER_NAME="flzx-updater"
  INSTALL_DIR="$etc_root/flzx-agent"
  AGENT_SYSTEMD_SERVICE_FILE="$etc_root/systemd/system/$AGENT_NAME.service"
  AGENT_OPENRC_SERVICE_FILE="$etc_root/init.d/$AGENT_NAME"
  UPDATER_SYSTEMD_SERVICE_FILE="$etc_root/systemd/system/$UPDATER_NAME.service"
  UPDATER_OPENRC_SERVICE_FILE="$etc_root/init.d/$UPDATER_NAME"
}
SERVICE_MANAGER="${SERVICE_MANAGER:-}"

ensure_alpine_runtime_dependencies() {
  [[ -f /etc/alpine-release ]] || return 0

  local missing_packages=()
  local privileged_command=""

  command -v curl >/dev/null 2>&1 || missing_packages+=(curl)
  command -v nft >/dev/null 2>&1 || missing_packages+=(nftables)
  command -v flock >/dev/null 2>&1 || missing_packages+=(flock)
  [[ -f /etc/ssl/certs/ca-certificates.crt ]] || missing_packages+=(ca-certificates)

  if [[ ${#missing_packages[@]} -eq 0 ]]; then
    return 0
  fi

  if [[ $EUID -ne 0 ]]; then
    if command -v sudo >/dev/null 2>&1; then
      privileged_command="sudo"
    elif command -v doas >/dev/null 2>&1; then
      privileged_command="doas"
    else
      echo "❌ Alpine 安装需要 root 权限，或已配置 sudo/doas 来安装依赖: ${missing_packages[*]}。" >&2
      return 1
    fi
  fi

  echo "📦 Alpine 缺少运行依赖，正在安装: ${missing_packages[*]}"
  if [[ -n "$privileged_command" ]]; then
    "$privileged_command" apk add --no-cache "${missing_packages[@]}"
  else
    apk add --no-cache "${missing_packages[@]}"
  fi
}

curl_https() {
  curl --proto '=https' --proto-redir '=https' "$@"
}

REALM_VERSION="2.9.6"

sha256_file() {
  local target="$1"
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$target" | awk '{print tolower($1)}'
    return 0
  fi
  if command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$target" | awk '{print tolower($1)}'
    return 0
  fi
  if command -v openssl >/dev/null 2>&1; then
    openssl dgst -sha256 "$target" | awk '{print tolower($NF)}'
    return 0
  fi
  echo "❌ 缺少 SHA-256 校验工具（sha256sum / shasum / openssl），拒绝安装未校验的二进制文件。" >&2
  return 1
}

verify_agent_binary() {
  local binary_path="$1"
  local arch expected_sha256 checksum_raw
  arch=$(get_architecture) || return 1

  expected_sha256=""
  if [[ -n "$PINNED_VERSION" ]]; then
    case "$arch" in
      amd64) expected_sha256="$PINNED_SHA256_AMD64" ;;
      arm64) expected_sha256="$PINNED_SHA256_ARM64" ;;
    esac
  fi

  if [[ -z "$expected_sha256" ]]; then
    echo "🔐 正在获取并校验 SHA-256 摘要..."
    checksum_raw=$(curl_https -fsSL "$CHECKSUM_URL") || return 1
    expected_sha256=$(printf '%s\n' "$checksum_raw" | awk 'NR==1 {print tolower($1)}')
  fi

  if [[ ! "$expected_sha256" =~ ^[0-9a-f]{64}$ ]]; then
    echo "❌ 无法获取有效的 Agent SHA-256 校验值，已中止安装。" >&2
    return 1
  fi

  actual_sha256=$(sha256_file "$binary_path") || return 1
  if [[ "$actual_sha256" != "$expected_sha256" ]]; then
    echo "❌ Agent 完整性校验失败：期望 ${expected_sha256}，实际 ${actual_sha256}" >&2
    return 1
  fi
  echo "✅ Agent SHA-256 校验通过: ${actual_sha256}"
  return 0
}

install_realm_binary() {
  local arch realm_arch expected_sha256 target_dir target_bin tmp_dir archive_url actual_sha256
  arch=$(get_architecture)
  case "$arch" in
    amd64)
      realm_arch="x86_64-unknown-linux-musl"
      expected_sha256="b1cc335547bea8bb2a88178bef12ec7f2363e36200e7ea1d4e1e67627929bf65"
      ;;
    arm64)
      realm_arch="aarch64-unknown-linux-musl"
      expected_sha256="f4c0318dd86854da483dcb7645b4f39cae2cc3f91c688fef969d53220b949488"
      ;;
    *)
      echo "❌ 当前架构 ${arch} 不支持安装。"
      return 1
      ;;
  esac

  target_dir="$INSTALL_DIR/bin"
  target_bin="$target_dir/realm"


  archive_url="https://github.com/zhboner/realm/releases/download/v${REALM_VERSION}/realm-${realm_arch}.tar.gz"
  tmp_dir=$(mktemp -d) || return 1
  echo "⬇️ 下载 realm ${REALM_VERSION} 中..."
  if ! curl_https -fsSL "$archive_url" -o "$tmp_dir/realm.tar.gz"; then
    rm -rf "$tmp_dir"
    echo "❌ realm 预装下载失败，停止安装。"
    return 1
  fi

  if ! actual_sha256=$(sha256_file "$tmp_dir/realm.tar.gz"); then
    rm -rf "$tmp_dir"
    echo "❌ 无法校验 realm 压缩包，停止安装。"
    return 1
  fi
  if [[ "$actual_sha256" != "$expected_sha256" ]]; then
    rm -rf "$tmp_dir"
    echo "❌ realm 校验失败，停止安装。"
    return 1
  fi

  mkdir -p "$target_dir" || return 1
  if tar -xzf "$tmp_dir/realm.tar.gz" -C "$tmp_dir" realm && [[ -f "$tmp_dir/realm" ]]; then
    chmod 755 "$tmp_dir/realm" && mv -f "$tmp_dir/realm" "$target_bin" || return 1
    echo "✅ realm ${REALM_VERSION} 已安装到: $target_bin"
  else
    echo "❌ realm 解压失败，停止安装。"
    rm -rf "$tmp_dir"
    return 1
  fi
  rm -rf "$tmp_dir"
}

ensure_download_url_initialized() {
  ensure_alpine_runtime_dependencies || return 1
  local arch version direct_url
  arch=$(get_architecture) || return 1
  version="${PINNED_VERSION:-${FLZX_AGENT_VERSION:-${FLZX_VERSION:-${VERSION:-}}}}"
  if [[ -n "$version" && "$version" != latest ]]; then
    direct_url="https://github.com/$REPO/releases/download/$version/flzx-agent-$arch"
  else
    direct_url="https://github.com/$REPO/releases/latest/download/flzx-agent-$arch"
  fi
  DOWNLOAD_URL="$direct_url"
  CHECKSUM_URL="${direct_url}.sha256"
}

json_escape() {
  local value="$1"
  value=${value//\\/\\\\}
  value=${value//\"/\\\"}
  value=${value//$'\n'/\\n}
  value=${value//$'\r'/\\r}
  value=${value//$'\t'/\\t}
  printf '%s' "$value"
}

write_agent_config() {
  local path="$1"
  local tmp_path="${path}.tmp"
  local trimmed_addr
  trimmed_addr=$(trim_whitespace "$SERVER_ADDR")
  (
    umask 077
    printf '{\n  "addr": "%s",\n  "secret": "%s"\n}\n' \
      "$(json_escape "$trimmed_addr")" \
      "$(json_escape "$SECRET")" > "$tmp_path"
  ) || {
    rm -f "$tmp_path"
    return 1
  }
  chmod 600 "$tmp_path" && mv -f "$tmp_path" "$path"
}

ensure_service_manager() {
  if [[ -n "$SERVICE_MANAGER" ]]; then
    case "$SERVICE_MANAGER" in
      systemd|openrc)
        return 0
        ;;
      *)
        echo "❌ 不支持的服务管理器: $SERVICE_MANAGER" >&2
        return 1
        ;;
    esac
  fi

  # Alpine uses OpenRC even if a systemctl compatibility command happens to be installed.
  if [[ -f /etc/alpine-release ]]; then
    if command -v rc-service >/dev/null 2>&1 && command -v rc-update >/dev/null 2>&1; then
      SERVICE_MANAGER="openrc"
      return 0
    fi
  elif command -v systemctl >/dev/null 2>&1 && [[ -d /run/systemd/system ]]; then
    SERVICE_MANAGER="systemd"
    return 0
  elif command -v rc-service >/dev/null 2>&1 && command -v rc-update >/dev/null 2>&1; then
    SERVICE_MANAGER="openrc"
    return 0
  fi

  echo "❌ 未检测到受支持的服务管理器（systemd 或 OpenRC）。" >&2
  return 1
}

agent_service_exists() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      [[ -f "$AGENT_SYSTEMD_SERVICE_FILE" ]] || \
        systemctl list-units --full -all 2>/dev/null | grep -Fq "$AGENT_NAME.service"
      ;;
    openrc)
      [[ -f "$AGENT_OPENRC_SERVICE_FILE" ]]
      ;;
  esac
}

stop_agent_service() {
  ensure_service_manager || return 1
  local name="${1:-$AGENT_NAME}"

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl stop "$name" 2>/dev/null
      ;;
    openrc)
      rc-service "$name" stop 2>/dev/null
      ;;
  esac
}

disable_agent_service() {
  ensure_service_manager || return 1
  local name="${1:-$AGENT_NAME}"

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl disable "$name" 2>/dev/null || true
      ;;
    openrc)
      rc-update del "$name" default 2>/dev/null || true
      ;;
  esac
}

ensure_service_accounts() {
  local name
  for name in flzx-agent flzx-realm flzx-meter; do
    if ! id "$name" >/dev/null 2>&1; then
      if command -v useradd >/dev/null 2>&1; then
        useradd -r -U -M -d /nonexistent -s "$(command -v nologin || echo /bin/false)" "$name" || return 1
      else
        addgroup -S "$name" && adduser -S -D -H -G "$name" -s /sbin/nologin "$name" || return 1
      fi
    fi
    [[ $(id -u "$name") != 0 && $(id -g "$name") != 0 && $(id -gn "$name") == "$name" ]] || return 1
  done
}

write_agent_service() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      mkdir -p "$(dirname "$AGENT_SYSTEMD_SERVICE_FILE")"
      local output=journal error=journal key value
      if [[ -f "$AGENT_SYSTEMD_SERVICE_FILE" ]]; then
        while IFS='=' read -r key value; do
          case "$value" in journal|null|inherit|journal+console|kmsg|kmsg+console|tty) ;; *) continue ;; esac
          case "$key" in StandardOutput) output=$value ;; StandardError) error=$value ;; esac
        done < "$AGENT_SYSTEMD_SERVICE_FILE"
      fi
      cat > "$AGENT_SYSTEMD_SERVICE_FILE" <<EOF
[Unit]
Description=FLZX Agent Service
After=network.target

[Service]
WorkingDirectory=$INSTALL_DIR
ExecStart=$INSTALL_DIR/$AGENT_NAME
Environment=GODEBUG=disablethp=1
Restart=on-failure
RestartSec=3
StandardOutput=$output
StandardError=$error
# The bootstrap drops all credentials before opening the control connection.
NoNewPrivileges=yes
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER CAP_SETGID CAP_SETUID CAP_NET_ADMIN
ProtectSystem=strict
ReadWritePaths=$INSTALL_DIR
PrivateTmp=yes
ProtectHome=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
LockPersonality=yes
UMask=0077
KillMode=mixed

[Install]
WantedBy=multi-user.target
EOF
      ;;
    openrc)
      mkdir -p "$(dirname "$AGENT_OPENRC_SERVICE_FILE")"
      cat > "$AGENT_OPENRC_SERVICE_FILE" <<EOF || return 1
#!/sbin/openrc-run

name="$AGENT_NAME"
description="FLZX Agent Service"
command="$INSTALL_DIR/$AGENT_NAME"
directory="$INSTALL_DIR"
command_background="yes"
pidfile="/run/\${RC_SVCNAME}.pid"
output_log="/dev/null"
error_log="/dev/null"

depend() {
  need net
}
EOF
      chmod +x "$AGENT_OPENRC_SERVICE_FILE"
      ;;
  esac
}

# The updater must survive the Agent's restart. Only the local service
# account can access its Unix socket. The Agent itself stays unprivileged.
write_updater_service() {
  case "$SERVICE_MANAGER" in
    systemd)
      cat > "$UPDATER_SYSTEMD_SERVICE_FILE" <<EOF
[Unit]
Description=FLZX Agent Updater
After=network.target

[Service]
WorkingDirectory=$INSTALL_DIR
ExecStart=$INSTALL_DIR/$AGENT_NAME -updater
Restart=on-failure
RestartSec=3
NoNewPrivileges=yes
CapabilityBoundingSet=CAP_CHOWN CAP_DAC_OVERRIDE CAP_FOWNER
ProtectSystem=strict
ReadWritePaths=$INSTALL_DIR
PrivateTmp=yes
ProtectHome=yes
ProtectKernelTunables=yes
ProtectControlGroups=yes
RestrictSUIDSGID=yes
LockPersonality=yes
UMask=0077

[Install]
WantedBy=multi-user.target
EOF
      ;;
    openrc)
      cat > "$UPDATER_OPENRC_SERVICE_FILE" <<EOF || return 1
#!/sbin/openrc-run

name="$UPDATER_NAME"
description="FLZX Agent Updater"
command="$INSTALL_DIR/$AGENT_NAME"
command_args="-updater"
directory="$INSTALL_DIR"
command_background="yes"
pidfile="/run/\${RC_SVCNAME}.pid"
output_log="/dev/null"
error_log="/dev/null"

depend() {
  need net
}
EOF
      chmod 755 "$UPDATER_OPENRC_SERVICE_FILE"
      ;;
  esac
}

enable_and_start_agent_service() {
  ensure_service_manager || return 1
  local name="${1:-$AGENT_NAME}"

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl daemon-reload &&
        systemctl enable "$name" &&
        systemctl start "$name" 9>&-
      ;;
    openrc)
      rc-update add "$name" default &&
        rc-service "$name" start 9>&-
      ;;
  esac
}

agent_service_is_active() {
  ensure_service_manager || return 1
  local name="${1:-$AGENT_NAME}"

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl is-active --quiet "$name"
      ;;
    openrc)
      rc-service "$name" status >/dev/null 2>&1
      ;;
  esac
}

agent_service_status() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl is-active "$AGENT_NAME" 2>/dev/null || true
      ;;
    openrc)
      rc-service "$AGENT_NAME" status 2>/dev/null || true
      ;;
  esac
}

remove_agent_service() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      rm -f "$AGENT_SYSTEMD_SERVICE_FILE" "$UPDATER_SYSTEMD_SERVICE_FILE"
      systemctl daemon-reload 2>/dev/null || true
      ;;
    openrc)
      rm -f "$AGENT_OPENRC_SERVICE_FILE" "$UPDATER_OPENRC_SERVICE_FILE"
      ;;
  esac
}

agent_service_status_hint() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      echo "systemctl status ${1:-$AGENT_NAME} --no-pager"
      ;;
    openrc)
      echo "rc-service ${1:-$AGENT_NAME} status"
      ;;
  esac
}
agent_service_file_path() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      echo "$AGENT_SYSTEMD_SERVICE_FILE"
      ;;
    openrc)
      echo "$AGENT_OPENRC_SERVICE_FILE"
      ;;
  esac
}

updater_service_file_path() {
  case "$SERVICE_MANAGER" in
    systemd) echo "$UPDATER_SYSTEMD_SERVICE_FILE" ;;
    openrc) echo "$UPDATER_OPENRC_SERVICE_FILE" ;;
    *) return 1 ;;
  esac
}

# Share an advisory lock with the online updater. Call from a subshell so
# every return path releases it. Service daemons must never inherit fd 9.
lock_agent_installation() {
  local lock="$INSTALL_DIR/.update.lock" mask
  if ! command -v flock >/dev/null 2>&1; then
    echo "❌ 需要 flock 命令，请安装 util-linux（Alpine 安装 flock）。" >&2
    return 1
  fi
  mask=$(umask)
  umask 077
  if [[ -L "$lock" || ( -e "$lock" && ! -f "$lock" ) ]] ||
      ! exec 9>>"$lock" || ! flock -n 9; then
    echo "❌ 无法锁定安装目录，请确认没有正在进行的升级或卸载。" >&2
    return 1
  fi
  umask "$mask"
}

wait_for_agent_service_active() {
  local attempt
  for attempt in 1 2 3; do
    if agent_service_is_active "${1:-$AGENT_NAME}"; then
      return 0
    fi
    if [[ $attempt -lt 3 ]]; then
      sleep 1
    fi
  done
  return 1
}

trim_whitespace() {
  local value="$1"
  value="${value#"${value%%[![:space:]]*}"}"
  value="${value%"${value##*[![:space:]]}"}"
  printf '%s' "$value"
}

# Keep this early check cheap. The verified replacement binary validates
# the actual JSON and address with the same parser it uses at startup.
validate_server_addr() {
  local addr
  addr=$(trim_whitespace "$SERVER_ADDR")
  if [[ -z "$addr" || "$addr" =~ [[:space:]] ]]; then
    echo "❌ 面板地址为空或包含空白字符。" >&2
    return 1
  fi
  if [[ "$addr" == *"://"* && "${addr,,}" != https://* && "${addr,,}" != wss://* ]]; then
    echo "❌ 面板地址仅支持 HTTPS/WSS 加密连接。" >&2
    return 1
  fi
}

stage_agent_binary() {
  local binary="$1" config="$2"
  rm -f "$binary"
  if ! curl_https -fsSL "$DOWNLOAD_URL" -o "$binary" || [[ ! -s "$binary" ]] ||
     ! verify_agent_binary "$binary" || ! chmod +x "$binary"; then
    rm -f "$binary"
    echo "❌ 下载或校验失败，当前服务未改动。" >&2
    return 1
  fi
  if ! "$binary" -check-config "$config"; then
    rm -f "$binary"
    echo "❌ 配置预检未通过，当前服务未改动。请确认节点密钥，并将 addr 改为 HTTPS/WSS 地址后重试。" >&2
    return 1
  fi
}

# 获取用户输入的配置参数
get_config_params() {
  if [[ -z "$SERVER_ADDR" || -z "$SECRET" ]]; then
    echo "请输入配置参数："
    
    if [[ -z "$SERVER_ADDR" ]]; then
      read -r -p "服务器地址 (仅支持 https://、wss://、域名:端口 或 IPv6): " SERVER_ADDR || return 1
    fi
    
    if [[ -z "$SECRET" ]]; then
      read -r -p "密钥: " SECRET || return 1
    fi
    
    if [[ -z "$SERVER_ADDR" || -z "$SECRET" ]]; then
      echo "❌ 参数不完整，操作取消。" >&2
      return 1
    fi
  fi
  validate_server_addr || return 1
}

# 解析命令行参数
while getopts "a:s:" opt; do
  case $opt in
    a) SERVER_ADDR="$OPTARG" ;;
    s) SECRET="$OPTARG" ;;
    *) echo "❌ 无效参数" >&2; exit 1 ;;
  esac
done

# 安装功能
install_agent() (
  echo "🚀 开始安装 FLZX agent..."

  if [[ ${FLZX_KEEP_CONFIG:-0} == 1 ]]; then
    [[ -f "$INSTALL_DIR/config.json" && ! -L "$INSTALL_DIR/config.json" ]] || return 1
  else
    get_config_params || return 1
  fi
  if [[ -L "$INSTALL_DIR" || -L "$INSTALL_DIR/bin" ]] || ! mkdir -p "$INSTALL_DIR/bin" ||
     ! chown root:root "$INSTALL_DIR" "$INSTALL_DIR/bin" || ! chmod 755 "$INSTALL_DIR" "$INSTALL_DIR/bin"; then
    echo "❌ 安装目录必须由 root 管理。" >&2
    return 1
  fi
  ensure_service_accounts || { echo "❌ 请检查 FLZX 三个专用系统账户和同名组" >&2; return 1; }
  ensure_service_manager || return 1
  ensure_download_url_initialized || return 1
  lock_agent_installation || return 1
  if ! command -v nft >/dev/null 2>&1 || ! nft list tables >/dev/null; then
    echo "❌ 需要 nftables 和计费权限，请在宿主机检查 nft list tables。" >&2
    return 1
  fi

  local target_binary="$INSTALL_DIR/$AGENT_NAME"
  local tmp_binary="$INSTALL_DIR/$AGENT_NAME.new"
  local backup_binary="$INSTALL_DIR/$AGENT_NAME.bak"
  local config_file="$INSTALL_DIR/config.json"
  local backup_config="$INSTALL_DIR/config.json.bak"
  local service_file=""
  local backup_service="$INSTALL_DIR/$AGENT_NAME.service.bak"
  local updater_file backup_updater="$INSTALL_DIR/$UPDATER_NAME.service.bak"
  service_file=$(agent_service_file_path) || return 1
  updater_file=$(updater_service_file_path) || return 1
  if [[ -L "$updater_file" || -L "$service_file" ]]; then
    echo "❌ 服务文件不能是符号链接。" >&2
    return 1
  fi

  # Check the proposed configuration without touching the running installation.
  local proposed
  proposed=$(mktemp "$INSTALL_DIR/.config-check.XXXXXX") || return 1
  if [[ ${FLZX_KEEP_CONFIG:-0} == 1 ]]; then
    cp "$config_file" "$proposed" || return 1
  else
    write_agent_config "$proposed" || return 1
  fi
  if ! stage_agent_binary "$tmp_binary" "$proposed"; then
    rm -f "$proposed"
    return 1
  fi
  rm -f "$proposed"
  install_realm_binary || return 1

  local has_backup_binary=0
  local has_backup_config=0
  local has_backup_service=0
  local had_existing_service=0
  rm -f "$backup_binary" "$backup_config" "$backup_service" "$backup_updater" || return 1

  if [[ -f "$target_binary" ]]; then
    if ! cp "$target_binary" "$backup_binary" || ! chmod +x "$backup_binary"; then
      rm -f "$tmp_binary" "$backup_binary"
      echo "❌ 备份已有程序失败，已中止安装并保留当前服务。" >&2
      return 1
    fi
    has_backup_binary=1
  fi
  if [[ -f "$config_file" ]]; then
    if ! ( umask 077 && cp -p "$config_file" "$backup_config" && chmod 600 "$backup_config" ); then
      rm -f "$tmp_binary" "$backup_binary" "$backup_config"
      echo "❌ 备份已有配置失败，已中止安装并保留当前服务。" >&2
      return 1
    fi
    has_backup_config=1
  fi
  if [[ -f "$service_file" ]]; then
    if ! cp -p "$service_file" "$backup_service"; then
      rm -f "$tmp_binary" "$backup_binary" "$backup_config" "$backup_service"
      echo "❌ 备份已有服务文件失败，已中止安装并保留当前服务。" >&2
      return 1
    fi
    has_backup_service=1
  fi

  local updater_was_active=0 updater_started=0
  if [[ -f "$updater_file" ]]; then
    cp -p "$updater_file" "$backup_updater" || return 1
    if agent_service_is_active "$UPDATER_NAME"; then
      updater_was_active=1
    fi
  fi

  local was_active=0
  local had_marker=0
  [[ -e "$INSTALL_DIR/.uninstalled" ]] && had_marker=1
  # Only a first migration creates these directories. A failed attempt must
  # not shadow changes the previous Agent makes before the next upgrade.
  local state_dir
  local -a missing_state_dirs=()
  for state_dir in "$INSTALL_DIR/realm-state" "$INSTALL_DIR/meter-state"; do
    if [[ ! -e "$state_dir" && ! -L "$state_dir" ]]; then
      missing_state_dirs+=("$state_dir")
    fi
  done

  local update_state="" file
  local -a update_files=(.update.json .agent-previous .update-restore .update-stage .update-backup)
  rollback_install() {
    rm -f "$tmp_binary"
    if [[ $updater_started -eq 1 ]]; then
      if ! stop_agent_service "$UPDATER_NAME" && agent_service_is_active "$UPDATER_NAME"; then
        echo "⚠️ 无法停止升级服务，请检查运行状态和 $INSTALL_DIR 中的备份。" >&2
        return 1
      fi
      if [[ ! -f "$backup_updater" ]]; then
        disable_agent_service "$UPDATER_NAME"
      fi
    fi
    if ! stop_agent_service >/dev/null 2>&1 && agent_service_is_active; then
      echo "⚠️ 无法停止新服务，请检查运行状态和 $INSTALL_DIR 中的备份。" >&2
      return 1
    fi
    local failed=0 quarantine=""
    # Rename whole directories under a private root-owned parent. Never
    # traverse a service account's files or discard pre-existing state.
    for state_dir in "${missing_state_dirs[@]}"; do
      [[ -e "$state_dir" || -L "$state_dir" ]] || continue
      if [[ -z "$quarantine" ]]; then
        quarantine=$(mktemp -d "$INSTALL_DIR/.failed-migration.XXXXXX") || { failed=1; break; }
        echo "⚠️ 本次失败迁移的状态保留在 $quarantine" >&2
      fi
      mv "$state_dir" "$quarantine/" || failed=1
    done
    if [[ $had_marker -eq 0 ]]; then rm -f "$INSTALL_DIR/.uninstalled" || failed=1; fi
    if [[ $has_backup_binary -eq 1 ]]; then
      mv -f "$backup_binary" "$target_binary" || failed=1
    else
      rm -f "$target_binary"
    fi
    if [[ $has_backup_config -eq 1 ]]; then
      mv -f "$backup_config" "$config_file" || failed=1
    else
      rm -f "$config_file"
    fi
    if [[ $has_backup_service -eq 1 ]]; then
      mv -f "$backup_service" "$service_file" || failed=1
    elif [[ $had_existing_service -eq 0 ]]; then
      disable_agent_service >/dev/null 2>&1 || true
      rm -f "$service_file"
    fi
    if [[ -f "$backup_updater" ]]; then
      mv -f "$backup_updater" "$updater_file" || failed=1
    else
      rm -f "$updater_file" || failed=1
    fi
    if [[ -n "$update_state" ]]; then
      for file in "${update_files[@]}"; do
        [[ -e "$update_state/$file" ]] || continue
        mv -f "$update_state/$file" "$INSTALL_DIR/$file" || failed=1
      done
      rmdir "$update_state" || failed=1
    fi
    if [[ $failed -ne 0 ]]; then
      echo "⚠️ 恢复文件失败，请检查 $INSTALL_DIR 中的备份。" >&2
      return 1
    fi
    if [[ $was_active -eq 1 ]]; then
      if ! enable_and_start_agent_service || ! wait_for_agent_service_active; then
        echo "⚠️ 已恢复原文件，但原服务重启失败。" >&2
        failed=1
      fi
    fi
    if [[ $updater_was_active -eq 1 ]]; then
      if ! enable_and_start_agent_service "$UPDATER_NAME" || ! wait_for_agent_service_active "$UPDATER_NAME"; then
        echo "⚠️ 已恢复原文件，但升级服务重启失败。" >&2
        failed=1
      fi
    fi
    return "$failed"
  }

  # Stop even during systemd's auto-restart delay to cancel a queued start.
  if [[ -f "$updater_file" ]] && ! stop_agent_service "$UPDATER_NAME" &&
     { [[ $SERVICE_MANAGER == systemd ]] || agent_service_is_active "$UPDATER_NAME"; }; then
    echo "❌ 停止升级服务失败，已取消替换。" >&2
    return 1
  fi
  if agent_service_exists; then
    had_existing_service=1
    if agent_service_is_active; then
      was_active=1
      if ! stop_agent_service; then
        echo "❌ 停止服务失败，已取消替换。" >&2
        if [[ $updater_was_active -eq 1 ]]; then enable_and_start_agent_service "$UPDATER_NAME"; fi
        return 1
      fi
    fi
  fi

  # A manual install supersedes the updater's rollback point. Keep it until
  # both new services have started, in case we must restore the old pair.
  update_state=$(mktemp -d "$INSTALL_DIR/.manual-upgrade.XXXXXX") || { rollback_install; return 1; }
  for file in "${update_files[@]}"; do
    [[ -e "$INSTALL_DIR/$file" ]] || continue
    mv "$INSTALL_DIR/$file" "$update_state/" || { rollback_install; return 1; }
  done

  if ! mv -f "$tmp_binary" "$target_binary" || ! chmod 755 "$target_binary"; then
    echo "❌ 替换 FLZX agent 程序失败。" >&2
    rollback_install
    return 1
  fi

  # 打印版本
  local installed_version=""
  installed_version=$("$target_binary" -V 2>/dev/null || true)
  echo "🔎 FLZX agent 版本：${installed_version}"

  if [[ ${FLZX_KEEP_CONFIG:-0} != 1 ]] && ! write_agent_config "$config_file"; then
    echo "❌ 写入配置文件失败。" >&2
    rollback_install
    return 1
  fi

  if [[ ${FLZX_KEEP_CONFIG:-0} != 1 ]]; then
    rm -f "$INSTALL_DIR/.uninstalled" || { rollback_install; return 1; }
  fi
  # 创建 systemd 或 OpenRC 服务
  if ! write_agent_service || ! write_updater_service; then
    echo "❌ 写入服务文件失败。" >&2
    rollback_install
    return 1
  fi

  # 启动服务并验证状态
  echo "🔄 启动并检查服务状态..."
  if ! enable_and_start_agent_service || ! wait_for_agent_service_active || ! (sleep 2 && agent_service_is_active); then
    echo "❌ FLZX agent 服务启动失败，请执行以下命令查看状态：" >&2
    agent_service_status_hint >&2
    rollback_install
    return 1
  fi

  updater_started=1
  if ! enable_and_start_agent_service "$UPDATER_NAME" || ! wait_for_agent_service_active "$UPDATER_NAME" ||
     ! (sleep 2 && agent_service_is_active "$UPDATER_NAME"); then
    echo "❌ FLZX 升级服务启动失败，请检查服务状态。" >&2
    agent_service_status_hint "$UPDATER_NAME" >&2
    rollback_install
    return 1
  fi
  rm -rf "$update_state"
  rm -f "$backup_binary" "$backup_config" "$backup_service" "$backup_updater"
  echo "✅ 安装完成，FLZX agent 和升级服务已启动并设置为开机启动。"
  echo "📁 配置目录: $INSTALL_DIR"
  echo "🔧 服务状态: $(agent_service_status)"
  return 0
)

# 卸载功能
uninstall_agent() (
  echo "🗑️ 开始卸载 FLZX agent..."
  ensure_service_manager || return 1
  if [[ ! -d "$INSTALL_DIR" || -L "$INSTALL_DIR" ]]; then
    echo "❌ FLZX agent 未安装。" >&2
    return 1
  fi

  read -r -p "确认卸载 FLZX agent 吗？此操作将删除所有相关文件 (y/N): " confirm || return 1
  if [[ "$confirm" != "y" && "$confirm" != "Y" ]]; then
    echo "❌ 取消卸载"
    return 0
  fi

  # 停止并禁用服务
  lock_agent_installation || return 1
  local updater_file
  updater_file=$(updater_service_file_path) || return 1
  if [[ -f "$updater_file" ]]; then
    if ! stop_agent_service "$UPDATER_NAME" && agent_service_is_active "$UPDATER_NAME"; then
      echo "❌ 无法停止升级服务，已取消卸载。" >&2
      return 1
    fi
    disable_agent_service "$UPDATER_NAME"
  fi
  if agent_service_exists; then
    echo "🛑 停止并禁用服务..."
    if ! stop_agent_service && agent_service_is_active; then
      echo "❌ 无法停止 Agent 服务，已取消卸载。" >&2
      return 1
    fi
    disable_agent_service
  fi

  # 停止可能残留的 realm 进程并清理 nftables 统计表
  pkill -f "$INSTALL_DIR/kernels/realm" 2>/dev/null || true
  if command -v nft >/dev/null 2>&1; then
    nft delete table inet flzx_kernel 2>/dev/null || true
  fi

  # 删除服务文件
  if [[ -f "$AGENT_SYSTEMD_SERVICE_FILE" || -f "$AGENT_OPENRC_SERVICE_FILE" || -f "$updater_file" ]]; then
    remove_agent_service
    echo "🧹 删除服务文件"
  fi

  # 删除安装目录
  if [[ -d "$INSTALL_DIR" ]]; then
    rm -rf "$INSTALL_DIR"
    echo "🧹 删除安装目录: $INSTALL_DIR"
  fi

  echo "✅ 卸载完成"
)

main() {
  resolve_agent_installation || return 1
  if [[ -n "$SERVER_ADDR" || -n "$SECRET" || ${FLZX_KEEP_CONFIG:-0} == 1 ]]; then
    install_agent
    return $?
  fi

  local choice
  echo "1. 安装或重装   2. 卸载   3. 退出   4. 保留配置升级"
  read -r -p "请选择操作 (1-4): " choice || return 1
  case "$choice" in
    1) install_agent ;;
    2) uninstall_agent ;;
    3) return 0 ;;
    4) FLZX_KEEP_CONFIG=1 install_agent ;;
    *) echo "❌ 无效选项" >&2; return 1 ;;
  esac
}

main
