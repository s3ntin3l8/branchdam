#!/usr/bin/env bash
# Table test for scripts/ocr-image-tag.sh: builds a throwaway tree per case
# from the repository's real deploy/ocr/ and compose.yaml, mutates it, and
# checks the printed tag, --check and --write. Run by `make test-ocr-tag`
# (part of `make check`) and the OCR workflow's `plan` job.
set -euo pipefail

repo=$(cd "$(dirname "$0")/.." && pwd)
script="$repo/scripts/ocr-image-tag.sh"
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
fails=0

# fresh <name>: a copy of the real inputs under $work/<name>.
fresh() {
  local d="$work/$1"
  mkdir -p "$d/deploy/ocr"
  cp "$repo/deploy/ocr/Dockerfile" "$repo/deploy/ocr/ocr_config.yaml" "$d/deploy/ocr/"
  cp "$repo/compose.yaml" "$d/"
  echo "$d"
}
set_tag() { sed -i.bak -E "/^[[:space:]]+image:/s#(/branchdam-ocr:)[^[:space:]]+#\\1$2#" "$1/compose.yaml" && rm -f "$1/compose.yaml.bak"; }
set_pin() { sed -i.bak -E "/^[[:space:]]*#/!s/paddleocr==[0-9][0-9A-Za-z.]*/paddleocr==$2/" "$1/deploy/ocr/Dockerfile" && rm -f "$1/deploy/ocr/Dockerfile.bak"; }
compose_tag() { grep -E '^[[:space:]]+image:' "$1/compose.yaml" | grep -oE '/branchdam-ocr:[^[:space:]]+' | cut -d: -f2; }
run() { OCR_TAG_ROOT="$1" "$script" "${@:2}"; }

pass() { echo "ok   $1"; }
fail() { echo "FAIL $1: $2"; fails=$((fails + 1)); }
expect_eq() { if [ "$2" = "$3" ]; then pass "$1"; else fail "$1" "got '$2', want '$3'"; fi; }
expect_ok() { if run "${@:2}" >/dev/null 2>&1; then pass "$1"; else fail "$1" "exited non-zero"; fi; }
expect_err() { if run "${@:2}" >/dev/null 2>&1; then fail "$1" "exited zero"; else pass "$1"; fi; }

base=$(run "$repo")
[[ "$base" =~ ^ppocrv[0-9]+-[a-z]+-[0-9] ]] || fail "repo tag" "'$base' is not ppocr<v>-<lang>-<version>"

d=$(fresh clean)
expect_ok "repository tree passes --check" "$d" --check

d=$(fresh r2)
set_tag "$d" "$base-r2"
expect_eq "-r2 is kept" "$(run "$d")" "$base-r2"
expect_ok "-r2 passes --check" "$d" --check

d=$(fresh r1)
set_tag "$d" "$base-r1"
expect_err "-r1 fails --check" "$d" --check
expect_err "-r1 is refused by --write" "$d" --write
expect_eq "-r1 left alone by --write" "$(compose_tag "$d")" "$base-r1"

d=$(fresh bump)
set_tag "$d" "$base-r3"
set_pin "$d" 9.9.9
expect_err "pin bump fails --check" "$d" --check
run "$d" --write >/dev/null
expect_eq "pin bump rewrites and drops -rN" "$(compose_tag "$d")" "${base%-*}-9.9.9"
expect_ok "rewritten tree passes --check" "$d" --check

d=$(fresh comment)
printf '# NOTE: paddleocr==8.8.8 broke serving\n' | cat - "$d/deploy/ocr/Dockerfile" > "$d/df" && mv "$d/df" "$d/deploy/ocr/Dockerfile"
expect_eq "a commented pin is ignored" "$(run "$d")" "$base"

d=$(fresh model)
sed -i.bak -E 's/latin_PP-OCRv5_mobile_rec/en_PP-OCRv6_mobile_rec/' "$d/deploy/ocr/ocr_config.yaml" && rm -f "$d/deploy/ocr/ocr_config.yaml.bak"
expect_eq "the recognition model sets the prefix" "$(run "$d")" "ppocrv6-en-${base##*-}"

d=$(fresh registry)
sed -i.bak -E 's#ghcr\.io/[^/]+/branchdam-ocr:#ghcr.io/someone/branchdam-ocr:#' "$d/compose.yaml" && rm -f "$d/compose.yaml.bak"
expect_ok "another registry path passes --check" "$d" --check

d=$(fresh nopin)
set_pin "$d" ""
sed -i.bak -E '/^[[:space:]]*#/!s/paddleocr==/paddleocr/' "$d/deploy/ocr/Dockerfile" && rm -f "$d/deploy/ocr/Dockerfile.bak"
expect_err "a missing pin fails" "$d"

[ "$fails" -eq 0 ] || { echo "$fails case(s) failed"; exit 1; }
echo "all ocr-image-tag cases passed"
