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

# 获取系统架构
get_architecture() {
    ARCH=$(uname -m)
    case $ARCH in
        x86_64)
            echo "amd64"
            ;;
        aarch64|arm64)
            echo "arm64"
            ;;
        *)
            echo "amd64"  # 默认使用 amd64
            ;;
    esac
}

# 安装目录
INSTALL_DIR="/etc/flzx-agent"
AGENT_NAME="flzx-agent"
AGENT_SYSTEMD_SERVICE_FILE="/etc/systemd/system/flzx-agent.service"
AGENT_OPENRC_SERVICE_FILE="/etc/init.d/flzx-agent"

resolve_agent_installation() {
  local etc_root="${AGENT_ETC_ROOT:-/etc}"
  AGENT_NAME="flzx-agent"
  INSTALL_DIR="$etc_root/flzx-agent"
  AGENT_SYSTEMD_SERVICE_FILE="$etc_root/systemd/system/$AGENT_NAME.service"
  AGENT_OPENRC_SERVICE_FILE="$etc_root/init.d/$AGENT_NAME"
}
SERVICE_MANAGER="${SERVICE_MANAGER:-}"

# 镜像加速配置（可由面板传入或交互式询问）
PROXY_ENABLED="${PROXY_ENABLED:-}"
PROXY_URL="${PROXY_URL:-}"

ensure_alpine_runtime_dependencies() {
  [[ -f /etc/alpine-release ]] || return 0

  local missing_packages=()
  local privileged_command=""

  command -v curl >/dev/null 2>&1 || missing_packages+=(curl)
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

# 镜像加速
maybe_proxy_url() {
  local url="$1"

  if [[ "$PROXY_ENABLED" == "false" ]]; then
    echo "$url"
    return
  fi

  local proxy="${PROXY_URL:-gcode.hostcentral.cc}"

  if [[ "$proxy" == https://* || "$proxy" == http://* ]]; then
    proxy="${proxy%/}"
  else
    proxy="https://${proxy%/}"
  fi

  echo "${proxy}/${url}"
}

ask_proxy_config() {
  if [[ -n "$PROXY_ENABLED" ]]; then
    return
  fi

  if [[ -n "$PROXY_URL" ]]; then
    PROXY_ENABLED="true"
    return
  fi

  echo ""
  echo "==============================================="
  echo "           GitHub 加速配置"
  echo "==============================================="
  if ! read -r -p "是否开启 GitHub 加速? (Y/n): " proxy_choice; then
    proxy_choice=""
  fi
  case "$proxy_choice" in
    n|N)
      PROXY_ENABLED="false"
      echo "已关闭加速，将直连 GitHub"
      ;;
    *)
      PROXY_ENABLED="true"
      if ! read -r -p "加速地址 (默认 gcode.hostcentral.cc): " input_url; then
        input_url=""
      fi
      PROXY_URL="${input_url:-gcode.hostcentral.cc}"
      echo "已开启加速: $PROXY_URL"
      ;;
  esac
  echo "==============================================="
}

resolve_latest_release_tag() {
  local effective_url tag api_tag latest_url api_url

  latest_url="https://github.com/${REPO}/releases/latest"
  api_url="https://api.github.com/repos/${REPO}/releases/latest"

  effective_url=$(curl -fsSL -o /dev/null -w '%{url_effective}' -L "$(maybe_proxy_url "$latest_url")" 2>/dev/null || true)
  tag="${effective_url##*/}"
  if [[ -n "$tag" && "$tag" != "latest" ]]; then
    echo "$tag"
    return 0
  fi

  api_tag=$(curl -fsSL "$(maybe_proxy_url "$api_url")" 2>/dev/null | grep -m1 '"tag_name"' | sed -E 's/.*"tag_name"[[:space:]]*:[[:space:]]*"([^"]+)".*/\1/' || true)
  if [[ -n "$api_tag" ]]; then
    echo "$api_tag"
    return 0
  fi

  return 1
}

resolve_version() {
  if [[ -n "${VERSION:-}" ]]; then
    echo "$VERSION"
    return 0
  fi
  if [[ -n "${FLZX_VERSION:-}" ]]; then
    echo "$FLZX_VERSION"
    return 0
  fi
  if [[ -n "${PINNED_VERSION:-}" ]]; then
    echo "$PINNED_VERSION"
    return 0
  fi

  if resolve_latest_release_tag; then
    return 0
  fi

  echo "❌ 无法获取最新版本号。你可以手动指定版本，例如：VERSION=<版本号> ./install.sh" >&2
  return 1
}

# 构建下载地址
build_download_url() {
    local ARCH=$(get_architecture)
    echo "https://github.com/${REPO}/releases/download/${RESOLVED_VERSION}/flzx-agent-${ARCH}"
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
  local arch expected_sha256 actual_sha256 checksum_url checksum_raw
  arch=$(get_architecture)

  expected_sha256=""
  if [[ -n "$PINNED_VERSION" && "${RESOLVED_VERSION:-}" == "$PINNED_VERSION" && -z "${FLZX_CUSTOM_DOWNLOAD_URL:-}" ]]; then
    case "$arch" in
      amd64) expected_sha256="$PINNED_SHA256_AMD64" ;;
      arm64) expected_sha256="$PINNED_SHA256_ARM64" ;;
    esac
  fi

  if [[ -z "$expected_sha256" ]]; then
    if [[ -n "${CHECKSUM_URL:-}" ]]; then
      checksum_url="$CHECKSUM_URL"
    elif [[ -n "${FLZX_CUSTOM_DOWNLOAD_URL:-}" ]]; then
      checksum_url="${DOWNLOAD_URL}.sha256"
    else
      # Unpinned fallback: fetch checksum directly from GitHub instead of the mirror.
      checksum_url="$(build_download_url).sha256"
    fi
    echo "🔐 正在获取并校验 SHA-256 摘要..."
    checksum_raw=$(curl -fsSL "$checksum_url" 2>/dev/null || true)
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
      echo "⚠️ 当前架构 ${arch} 暂未预装 realm，将在首次下发规则时自动处理。"
      return 0
      ;;
  esac

  target_dir="$INSTALL_DIR/kernels/realm/bin/$REALM_VERSION"
  target_bin="$target_dir/realm"
  if [[ -x "$target_bin" ]]; then
    echo "⏭️ realm ${REALM_VERSION} 已存在: $target_bin"
    return 0
  fi

  archive_url=$(maybe_proxy_url "https://github.com/zhboner/realm/releases/download/v${REALM_VERSION}/realm-${realm_arch}.tar.gz")
  tmp_dir=$(mktemp -d)
  echo "⬇️ 下载 realm ${REALM_VERSION} 中..."
  if ! curl -fsSL "$archive_url" -o "$tmp_dir/realm.tar.gz"; then
    rm -rf "$tmp_dir"
    echo "⚠️ realm 预装下载失败，将在首次下发规则时自动重试。"
    return 0
  fi

  if ! actual_sha256=$(sha256_file "$tmp_dir/realm.tar.gz"); then
    rm -rf "$tmp_dir"
    echo "⚠️ 无法校验 realm 压缩包，已跳过预装。"
    return 0
  fi
  if [[ "$actual_sha256" != "$expected_sha256" ]]; then
    rm -rf "$tmp_dir"
    echo "⚠️ realm 校验失败，将在首次下发规则时自动重试。"
    return 0
  fi

  mkdir -p "$target_dir"
  if tar -xzf "$tmp_dir/realm.tar.gz" -C "$tmp_dir" realm && [[ -f "$tmp_dir/realm" ]]; then
    mv "$tmp_dir/realm" "$target_bin"
    chmod 755 "$target_bin"
    echo "✅ realm ${REALM_VERSION} 已安装到: $target_bin"
  else
    echo "⚠️ realm 解压失败，将在首次下发规则时自动重试。"
  fi
  rm -rf "$tmp_dir"
}

ensure_download_url_initialized() {
  ensure_alpine_runtime_dependencies || return 1

  if [[ -n "${DOWNLOAD_URL:-}" ]]; then
    FLZX_CUSTOM_DOWNLOAD_URL=1
    return 0
  fi

  RESOLVED_VERSION=$(resolve_version) || return 1
  local direct_url
  direct_url=$(build_download_url)
  DOWNLOAD_URL=$(maybe_proxy_url "$direct_url")
  if [[ -z "${CHECKSUM_URL:-}" ]]; then
    CHECKSUM_URL="${direct_url}.sha256"
  fi
}



# 显示菜单
show_menu() {
  echo "==============================================="
  echo "              管理脚本"
  echo "==============================================="
  echo "请选择操作："
  echo "1. 安装"
  echo "2. 更新"  
  echo "3. 卸载"
  echo "4. 退出"
  echo "==============================================="
}

# 删除脚本自身
delete_self() {
  echo ""
  echo "🗑️ 操作已完成，正在清理脚本文件..."
  SCRIPT_PATH="$(readlink -f "$0" 2>/dev/null || realpath "$0" 2>/dev/null || echo "$0")"
  sleep 1
  rm -f "$SCRIPT_PATH" && echo "✅ 脚本文件已删除" || echo "❌ 删除脚本文件失败"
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
  printf '{\n  "addr": "%s",\n  "secret": "%s"\n}\n' \
    "$(json_escape "$SERVER_ADDR")" \
    "$(json_escape "$SECRET")" > "$path"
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

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl stop "$AGENT_NAME" 2>/dev/null || true
      ;;
    openrc)
      rc-service "$AGENT_NAME" stop 2>/dev/null || true
      ;;
  esac
}

disable_agent_service() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl disable "$AGENT_NAME" 2>/dev/null || true
      ;;
    openrc)
      rc-update del "$AGENT_NAME" default 2>/dev/null || true
      ;;
  esac
}

write_agent_service() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      mkdir -p "$(dirname "$AGENT_SYSTEMD_SERVICE_FILE")"
      cat > "$AGENT_SYSTEMD_SERVICE_FILE" <<EOF
[Unit]
Description=FLZX Agent Service
After=network.target

[Service]
WorkingDirectory=$INSTALL_DIR
ExecStart=$INSTALL_DIR/$AGENT_NAME
Environment=GODEBUG=disablethp=1
Restart=on-failure
StandardOutput=null
StandardError=null

[Install]
WantedBy=multi-user.target
EOF
      ;;
    openrc)
      mkdir -p "$(dirname "$AGENT_OPENRC_SERVICE_FILE")"
      cat > "$AGENT_OPENRC_SERVICE_FILE" <<EOF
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

enable_and_start_agent_service() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl daemon-reload
      systemctl enable "$AGENT_NAME"
      systemctl start "$AGENT_NAME"
      ;;
    openrc)
      rc-update add "$AGENT_NAME" default
      rc-service "$AGENT_NAME" start
      ;;
  esac
}

start_agent_service() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl start "$AGENT_NAME"
      ;;
    openrc)
      rc-service "$AGENT_NAME" start
      ;;
  esac
}

agent_service_is_active() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      systemctl is-active --quiet "$AGENT_NAME"
      ;;
    openrc)
      rc-service "$AGENT_NAME" status >/dev/null 2>&1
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
      rm -f "$AGENT_SYSTEMD_SERVICE_FILE"
      systemctl daemon-reload 2>/dev/null || true
      ;;
    openrc)
      rm -f "$AGENT_OPENRC_SERVICE_FILE"
      ;;
  esac
}

agent_service_status_hint() {
  ensure_service_manager || return 1

  case "$SERVICE_MANAGER" in
    systemd)
      echo "systemctl status $AGENT_NAME --no-pager"
      ;;
    openrc)
      echo "rc-service $AGENT_NAME status"
      ;;
  esac
}



# 获取用户输入的配置参数
get_config_params() {
  if [[ -z "$SERVER_ADDR" || -z "$SECRET" ]]; then
    echo "请输入配置参数："
    
    if [[ -z "$SERVER_ADDR" ]]; then
      read -p "服务器地址: " SERVER_ADDR
    fi
    
    if [[ -z "$SECRET" ]]; then
      read -p "密钥: " SECRET
    fi
    
    if [[ -z "$SERVER_ADDR" || -z "$SECRET" ]]; then
      echo "❌ 参数不完整，操作取消。"
      exit 1
    fi
  fi
}

# 解析命令行参数
while getopts "a:s:" opt; do
  case $opt in
    a) SERVER_ADDR="$OPTARG" ;;
    s) SECRET="$OPTARG" ;;
    *) echo "❌ 无效参数"; exit 1 ;;
  esac
done

# 安装功能
install_agent() {
  echo "🚀 开始安装 FLZX agent..."

  ask_proxy_config
  ensure_download_url_initialized || exit 1

  get_config_params

  ensure_service_manager || exit 1

  mkdir -p "$INSTALL_DIR"

  local tmp_binary="$INSTALL_DIR/$AGENT_NAME.new"

  # 停止并禁用已有服务
  if agent_service_exists; then
    echo "🔍 检测到已存在的FLZX agent服务"
    stop_agent_service
    echo "🛑 停止服务"
    disable_agent_service
    echo "🚫 禁用自启"
  fi

  # 下载 FLZX agent
  echo "⬇️ 下载 FLZX agent 中..."
  rm -f "$tmp_binary"
  if ! curl -fsSL "$DOWNLOAD_URL" -o "$tmp_binary" || [[ ! -s "$tmp_binary" ]]; then
    rm -f "$tmp_binary"
    echo "❌ 下载失败，请检查网络或下载链接。"
    exit 1
  fi
  if ! verify_agent_binary "$tmp_binary"; then
    rm -f "$tmp_binary"
    exit 1
  fi
  mv "$tmp_binary" "$INSTALL_DIR/$AGENT_NAME"
  chmod +x "$INSTALL_DIR/$AGENT_NAME"
  echo "✅ 下载完成"

  # 打印版本
  echo "🔎 FLZX agent 版本：$($INSTALL_DIR/$AGENT_NAME -V)"

  # 在 agent 目录内预装 realm
  install_realm_binary

  # 写入 config.json (安装时总是创建新的)
  CONFIG_FILE="$INSTALL_DIR/config.json"
  echo "📄 创建新配置: config.json"
  write_agent_config "$CONFIG_FILE"

  # 加强权限
  chmod 600 "$INSTALL_DIR/config.json"

  # 创建 systemd 或 OpenRC 服务
  write_agent_service

  # 启动服务
  enable_and_start_agent_service

  # 检查状态
  echo "🔄 检查服务状态..."
  if agent_service_is_active; then
    echo "✅ 安装完成，FLZX agent服务已启动并设置为开机启动。"
    echo "📁 配置目录: $INSTALL_DIR"
    echo "🔧 服务状态: $(agent_service_status)"
  else
    echo "❌ FLZX agent服务启动失败，请执行以下命令查看状态："
    agent_service_status_hint
  fi
}

# 更新功能
update_agent() {
  echo "🔄 开始更新 FLZX agent..."
  
  if [[ ! -d "$INSTALL_DIR" ]]; then
    echo "❌ FLZX agent 未安装，请先选择安装。"
    return 1
  fi

  ask_proxy_config
  ensure_download_url_initialized || return 1
  
  echo "📥 使用下载地址: $DOWNLOAD_URL"
  
  ensure_service_manager || return 1
  
  # 先下载新版本
  echo "⬇️ 下载最新版本..."
  rm -f "$INSTALL_DIR/$AGENT_NAME.new"
  if ! curl -fsSL "$DOWNLOAD_URL" -o "$INSTALL_DIR/$AGENT_NAME.new" || [[ ! -s "$INSTALL_DIR/$AGENT_NAME.new" ]]; then
    rm -f "$INSTALL_DIR/$AGENT_NAME.new"
    echo "❌ 下载失败。"
    return 1
  fi
  if ! verify_agent_binary "$INSTALL_DIR/$AGENT_NAME.new"; then
    rm -f "$INSTALL_DIR/$AGENT_NAME.new"
    return 1
  fi

  # 停止服务
  if agent_service_exists; then
    echo "🛑 停止 FLZX agent 服务..."
    stop_agent_service
  fi

  # 替换文件
  mv "$INSTALL_DIR/$AGENT_NAME.new" "$INSTALL_DIR/$AGENT_NAME"
  chmod +x "$INSTALL_DIR/$AGENT_NAME"
  
  # 打印版本
  echo "🔎 新版本：$($INSTALL_DIR/$AGENT_NAME -V)"

  # 确保 realm 已安装
  install_realm_binary

  # 重启服务
  echo "🔄 重启服务..."
  start_agent_service
  
  echo "✅ 更新完成，服务已重新启动。"
}

# 卸载功能
uninstall_agent() {
  echo "🗑️ 开始卸载 FLZX agent..."
  ensure_service_manager || return 1
  if [[ ! -d "$INSTALL_DIR" ]]; then
    echo "❌ FLZX agent 未安装。"
    return 1
  fi

  read -p "确认卸载 FLZX agent 吗？此操作将删除所有相关文件 (y/N): " confirm
  if [[ "$confirm" != "y" && "$confirm" != "Y" ]]; then
    echo "❌ 取消卸载"
    return 0
  fi

  # 停止并禁用服务
  if agent_service_exists; then
    echo "🛑 停止并禁用服务..."
    stop_agent_service
    disable_agent_service
  fi

  # 停止可能残留的 realm 进程并清理 nftables 统计表
  pkill -f "$INSTALL_DIR/kernels/realm" 2>/dev/null || true
  if command -v nft >/dev/null 2>&1; then
    nft delete table inet flzx_kernel 2>/dev/null || true
  fi

  # 删除服务文件
  if [[ -f "$AGENT_SYSTEMD_SERVICE_FILE" || -f "$AGENT_OPENRC_SERVICE_FILE" ]]; then
    remove_agent_service
    echo "🧹 删除服务文件"
  fi

  # 删除安装目录
  if [[ -d "$INSTALL_DIR" ]]; then
    rm -rf "$INSTALL_DIR"
    echo "🧹 删除安装目录: $INSTALL_DIR"
  fi

  echo "✅ 卸载完成"
}

# 主逻辑
main() {
  resolve_agent_installation || return 1
  # 如果提供了命令行参数，直接执行安装
  if [[ -n "$SERVER_ADDR" && -n "$SECRET" ]]; then
    install_agent
    delete_self
    exit 0
  fi

  # 显示交互式菜单
  while true; do
    show_menu
    read -p "请输入选项 (1-4): " choice
    
    case $choice in
      1)
        get_config_params
        resolve_agent_installation || exit 1
        install_agent
        delete_self
        exit 0
        ;;
      2)
        update_agent
        delete_self
        exit 0
        ;;
      3)
        uninstall_agent
        delete_self
        exit 0
        ;;
      4)
        echo "👋 退出脚本"
        delete_self
        exit 0
        ;;
      *)
        echo "❌ 无效选项，请输入 1-4"
        echo ""
        ;;
    esac
  done
}

# 执行主函数
main
