#!/usr/bin/env bash
# Scan the local CI image or each platform of an immutable release index.
set -euo pipefail
target=${1:?expected docker:image or registry:image@sha256:digest}
shift
(( $# > 0 )) || exit 1
work=$(mktemp -d)
trap 'rm -rf -- "$work"' EXIT

# Linux AMD64 GitHub runners scan both architectures without running the images.
archive=grype_0.124.0_linux_amd64.tar.gz
sha=eac3d7bfde660dcf286c32da3e470e1dd957fe5fe31bf4b32967587b35fb28fe
curl --proto '=https' --proto-redir '=https' --retry 3 -fsSL \
  "https://github.com/anchore/grype/releases/download/v0.124.0/$archive" -o "$work/$archive"
echo "$sha  $work/$archive" | sha256sum --check -
tar -xzf "$work/$archive" -C "$work" grype

case "$target" in
  registry:*@sha256:*)
    ref=${target#registry:}
    docker buildx imagetools inspect --raw "$ref" > "$work/index.json"
    ;;
  docker:*) ;;
  *) echo 'Expected a local image or a pinned registry digest' >&2; exit 1 ;;
esac

failed=0
for platform in "$@"; do
  source=$target
  if [[ $target == registry:* ]]; then
    # Ignore BuildKit attestations and reject an absent or ambiguous platform.
    digest=$(jq -er --arg p "$platform" '
      [.manifests[] | select((.platform.os + "/" + .platform.architecture) == $p) | .digest]
      | select(length == 1) | .[0] | select(test("^sha256:[0-9a-f]{64}$"))
    ' "$work/index.json")
    source="registry:${ref%@*}@$digest"
  fi
  echo "::group::Grype $platform $source"
  "$work/grype" "$source" --platform "$platform" --fail-on high || failed=1
  echo "::endgroup::"
done
exit "$failed"
