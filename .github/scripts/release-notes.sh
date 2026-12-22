#!/usr/bin/env bash
# Prints the GitHub Release notes for a version: its section of
# doc/changelog.md (or, when it has none, the commits since the previous
# release), the images and the install commands.
#
# Usage: release-notes.sh VERSION REPO IMAGE_PREFIX [SHA] [COMPONENT]
#   REPO          owner/name, e.g. shanyang242/flzx
#   IMAGE_PREFIX  registry/owner, e.g. ghcr.io/shanyang242
#   SHA           the commit being released (default HEAD)
set -euo pipefail

VERSION="$1"
REPO="$2"
IMAGE_PREFIX="$3"
SHA="${4:-HEAD}"
COMPONENT="${5:-full}"
tag="$VERSION"
if [[ "$COMPONENT" != full ]]; then tag="$COMPONENT-$VERSION"; fi
CHANGELOG="${CHANGELOG:-doc/changelog.md}"

# The version's section: from "## VERSION" up to the next "## " heading,
# without the heading and the date line under it.
changes=""
if [ -f "$CHANGELOG" ]; then
  heading="$VERSION"
  if grep -Fxq "## $tag" "$CHANGELOG"; then heading="$tag"; fi
  changes=$(awk -v v="$heading" '
    /^## / { if (found) exit; if ($2 == v) { found = 1; next } }
    found && !started && /^[0-9]{4}-[0-9]{2}-[0-9]{2}$/ { next }
    found && /[^[:space:]]/ { started = 1 }
    found && started { print }
  ' "$CHANGELOG")
  # Changelog links are relative to the docs; point them at the site.
  changes=$(printf '%s\n' "$changes" | sed -E \
    -e "s#\]\(\./guide/([^)#]+)\.md#](https://${REPO%%/*}.github.io/${REPO#*/}/guide/\1#g" \
    -e "s#\]\(\./([^)#]+)\.md#](https://${REPO%%/*}.github.io/${REPO#*/}/\1#g")
fi

matches=(--match '[0-9]*')
if [[ "$COMPONENT" != full ]]; then matches+=(--match "$COMPONENT-[0-9]*"); fi
prev=$(git describe --tags --abbrev=0 "${matches[@]}" --exclude "$tag" "$SHA" 2>/dev/null || true)

if [ -z "$(printf '%s' "$changes" | tr -d '[:space:]')" ]; then
  range="$SHA"
  [ -n "$prev" ] && range="$prev..$SHA"
  changes=$(git log --no-merges -n 50 --format='- %s' "$range")
  [ -n "$changes" ] || changes="- 没有新的提交"
fi

echo "## 更新内容"
echo
printf '%s\n' "$changes"
echo
if [ -n "$prev" ]; then
  echo "完整改动见 [\`$prev...$tag\`](https://github.com/$REPO/compare/$prev...$tag) · [更新日志](https://${REPO%%/*}.github.io/${REPO#*/}/changelog)"
  echo
fi

echo "## Docker 镜像"
echo
echo '```bash'
for part in backend frontend agent; do
  if [[ "$COMPONENT" == full || "$COMPONENT" == "$part" ]]; then
    image="flzx-panel-$part"
    if [[ "$part" == agent ]]; then image="flzx-agent"; fi
    echo "docker pull $IMAGE_PREFIX/$image:$VERSION"
  fi
done
echo '```'
echo
case "$COMPONENT" in
  frontend|backend)
    echo "在部署目录使用本次发布的 Compose 文件，保留原有 \`.env\` 配置，单独设置 \`FLZX_${COMPONENT^^}_VERSION=$VERSION\`。"
    echo
    echo '```bash'
    echo "docker compose -f docker-compose-v4.yml up -d --no-deps --pull always $COMPONENT"
    echo '```'
    ;;
  agent|full)
    echo "安装脚本对应 \`FLZX_AGENT_VERSION=$tag\`。"
    if [[ -n "${INSTALL_SHA:-}" ]]; then
      echo "校验值为 \`FLZX_INSTALL_SCRIPT_SHA256=$INSTALL_SHA\`。"
    fi
    ;;
esac
