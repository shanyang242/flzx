#!/usr/bin/env bash
# Promote tags only after every selected image has passed both platform scans.
set -euo pipefail
image=${1:?missing image repository}
shift
metadata=$(mktemp)
trap 'rm -f -- "$metadata"' EXIT
docker buildx build --pull --no-cache --platform linux/amd64,linux/arm64 \
  --metadata-file "$metadata" \
  --output "type=image,name=$image,push-by-digest=true,name-canonical=true,push=true" \
  "$@"
digest=$(jq -er '."containerimage.digest" | select(test("^sha256:[0-9a-f]{64}$"))' "$metadata")
bash .github/scripts/scan-image.sh "registry:$image@$digest" linux/amd64 linux/arm64
echo "digest=$digest" >> "$GITHUB_OUTPUT"
