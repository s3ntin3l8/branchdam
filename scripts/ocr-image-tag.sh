#!/usr/bin/env bash
# Derives the OCR engine image tag (docs/ocr.md "Engine") from deploy/ocr/
# and keeps compose.yaml's branchdam-ocr `image:` in step with it.
#
#   tag = ppocr<version>-<language>-<paddleocr version>[-r<N>]
#
# <version> and <language> come from the recognition model in
# deploy/ocr/ocr_config.yaml (`latin_PP-OCRv5_mobile_rec` -> ppocrv5-latin),
# the paddleocr version from the `paddleocr==` pin in deploy/ocr/Dockerfile.
# `-r<N>` (N >= 2) is the one manual part: add it in compose.yaml for an
# engine change that moves neither (a detector, system package or serving
# dependency change). It is kept while the derived part is unchanged and
# dropped when that moves.
#
# Usage: scripts/ocr-image-tag.sh            print the expected tag
#        scripts/ocr-image-tag.sh --check    fail if compose.yaml disagrees
#        scripts/ocr-image-tag.sh --write    rewrite compose.yaml to match
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
dockerfile="$root/deploy/ocr/Dockerfile"
config="$root/deploy/ocr/ocr_config.yaml"
compose="$root/compose.yaml"
image="ghcr.io/s3ntin3l8/branchdam-ocr"

die() { echo "ocr-image-tag: $*" >&2; exit 1; }

version=$(grep -oE 'paddleocr==[0-9][0-9A-Za-z.]*' "$dockerfile" | head -n1 | cut -d= -f3) ||
  die "no paddleocr==<version> pin in deploy/ocr/Dockerfile"
[ -n "$version" ] || die "no paddleocr==<version> pin in deploy/ocr/Dockerfile"

# The model_name that ends in _rec is the recognition model.
rec=$(sed -nE 's/^[[:space:]]*model_name:[[:space:]]*([A-Za-z0-9_-]+_rec)[[:space:]]*(#.*)?$/\1/p' "$config" | head -n1)
[ -n "$rec" ] || die "no *_rec model_name in deploy/ocr/ocr_config.yaml"
if ! [[ "$rec" =~ ^([A-Za-z]+)_PP-OCR(v[0-9]+)_ ]]; then
  die "recognition model '$rec' is not <language>_PP-OCR<version>_..."
fi
# tr, not ${x,,}: macOS still ships bash 3.2.
model=$(printf 'ppocr%s-%s' "${BASH_REMATCH[2]}" "${BASH_REMATCH[1]}" | tr '[:upper:]' '[:lower:]')
base="${model}-${version}"

line=$(grep -nE "^[[:space:]]+image:[[:space:]]*${image}:" "$compose" || true)
[ "$(printf '%s' "$line" | grep -c .)" -eq 1 ] || die "compose.yaml needs exactly one 'image: ${image}:<tag>' line"
lineno="${line%%:*}"
current="${line#*"${image}:"}"
current="${current%%[[:space:]]*}"

# Keep a manual -rN on an unchanged base; anything else becomes the base.
expected="$base"
if [[ "$current" =~ ^${base//./\\.}-r([0-9]+)$ ]] && [ "${BASH_REMATCH[1]}" -ge 2 ]; then
  expected="$current"
fi

case "${1:-}" in
  "")
    echo "$expected"
    ;;
  --check)
    if [ "$current" != "$expected" ]; then
      die "compose.yaml tags the engine '${current}', deploy/ocr/ says '${expected}'. Run 'make ocr-tag'."
    fi
    ;;
  --write)
    if [ "$current" != "$expected" ]; then
      sed -i.bak -E "${lineno}s#(${image}:)[^[:space:]]+#\\1${expected}#" "$compose"
      rm -f "$compose.bak"
      echo "ocr-image-tag: compose.yaml engine tag ${current} -> ${expected}"
    fi
    ;;
  *)
    die "usage: $0 [--check|--write]"
    ;;
esac
