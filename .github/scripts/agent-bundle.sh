#!/usr/bin/env bash
# Build the installer from the release copy only. PINNED_VERSION is the
# GitHub tag used for binary downloads, which may include the agent- prefix.
set -euo pipefail
tag=${1:?missing Agent release tag}
repo=${2:?missing repository}
out=${3:?missing output directory}
[[ "$tag" =~ ^(agent-)?[0-9][0-9a-zA-Z.-]*$ && "$repo" =~ ^[0-9A-Za-z_.-]+/[0-9A-Za-z_.-]+$ ]]

cp install.sh "$out/install.sh"
cd "$out"
sed -i -E "s|^REPO=\"[^\"]*\"|REPO=\"$repo\"|; s|^PINNED_VERSION=\"\"|PINNED_VERSION=\"$tag\"|" install.sh
grep -Fxq "REPO=\"$repo\"" install.sh
grep -Fxq "PINNED_VERSION=\"$tag\"" install.sh
for arch in amd64 arm64; do
  name="flzx-agent-$arch"
  sha256sum "$name" > "$name.sha256"
  read -r digest _ < "$name.sha256"
  key="PINNED_SHA256_${arch^^}"
  sed -i "s|^$key=\"\"|$key=\"$digest\"|" install.sh
  grep -Fxq "$key=\"$digest\"" install.sh
done
bash -n install.sh
sha256sum install.sh > install.sh.sha256
read -r digest _ < install.sh.sha256
echo "install_sha=$digest" >> "$GITHUB_OUTPUT"
