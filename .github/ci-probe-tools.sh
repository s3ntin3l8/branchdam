#!/usr/bin/env bash
# ci-probe-tools.sh -- install the media-probe binaries the Go test job needs.
#
# Every test that probes real media (internal/probe, and the EXIF / sidecar
# round trips in internal/pipeline, internal/metadata, internal/thumbs) calls
# requireTool(t, "exiftool") / requireTool(t, "ffmpeg") and SKIPS itself when
# the binary is missing. The shared ci-go.yml workflow installs only Go tooling
# (gotestsum, govulncheck) and takes no input for extra apt packages, so
# without this step those tests never actually run on CI -- including #733's
# sidecar-refresh acceptance tests. The repo's own pre-build hook
# (.github/ci-prebuild.sh, which ci-go.yml runs before vet/build/test) calls
# this script, which is where a caller-owned setup step can live.
#
# Deliberately a no-op outside GitHub Actions: on a developer machine and in
# compose-dev.yaml the tools are the host's business, and nothing here may
# reach for sudo. Inside CI an install that does not produce all three binaries
# is fatal rather than a warning, so the tests can never quietly go back to
# skipping.
set -euo pipefail

if [ -z "${GITHUB_ACTIONS:-}" ]; then
  # Nothing is installed outside CI: the tools are the host's (or the dev
  # container image's) business, and nothing here may reach for sudo.
  #
  # The notice below is for the callers that actually run `go test` -- `make
  # check`/`make test` and the pre-commit go-test hook run it without -v, so a
  # developer missing a binary would never see the SKIP lines and could take a
  # green run for real coverage. compose-dev.yaml's backend calls the same
  # pre-build hook but only to stub web/dist before `go run`; its
  # golang:bookworm image has none of the binaries, and no test runs there, so
  # the notice would be noise about coverage that does not exist. That one
  # container sets BRANCHDAM_PROBE_TOOLS_NOTICE=off to silence it. A dedicated
  # opt-out is used instead of a general variable such as BRANCHDAM_CONFIG,
  # which the docs describe and the demo also sets: keying on that would hide
  # the notice for a developer who exported it on their own host, exactly the
  # silent skip this scan exists to surface.
  #
  # All three binaries are checked, matching the CI-side loop below:
  # requireTool(t, "ffprobe") gates several internal/probe round trips, so a
  # host with ffmpeg but no ffprobe would otherwise skip them silently.
  if [ "${BRANCHDAM_PROBE_TOOLS_NOTICE:-}" != "off" ]; then
    missing=()
    for tool in exiftool ffmpeg ffprobe; do
      command -v "$tool" >/dev/null || missing+=("$tool")
    done
    if [ ${#missing[@]} -gt 0 ]; then
      echo "probe tools missing (${missing[*]}): the probe-backed tests will SKIP; CI installs them via .github/ci-probe-tools.sh" >&2
    fi
  fi
  exit 0
fi

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "$SCRIPT_DIR/.." && pwd)"
# shellcheck source=../scripts/exiftool-version.env
source "${REPO_ROOT}/scripts/exiftool-version.env"

need_exiftool=0
if ! command -v exiftool >/dev/null || [ "$(exiftool -ver 2>/dev/null || true)" != "$EXIFTOOL_VERSION" ]; then
  need_exiftool=1
fi

# ffmpeg/ffprobe come from the image the Dockerfile copies them from, not from
# apt: Ubuntu's 6.1 cannot stitch HEIC tile grids (7.1 or newer can), and CI
# should test the binaries that ship. Reading the digest from the Dockerfile
# keeps one pin. /usr/local/bin precedes a distro ffmpeg on PATH.
ffmpeg_image="$(awk '$1 == "FROM" && $2 ~ /^mwader\/static-ffmpeg@sha256:/ { print $2 }' "${REPO_ROOT}/Dockerfile")"
if [ -z "$ffmpeg_image" ]; then
  echo "::error::no pinned mwader/static-ffmpeg image found in the Dockerfile"
  exit 1
fi
echo "::group::install ffmpeg and ffprobe from ${ffmpeg_image}"
# Every network call here is bounded, so a stalled connection fails with its own
# name instead of using up the job's time budget. The download in
# install-exiftool.sh carries the same kind of bound in its curl flags. The
# environment overrides exist for scripts/demo/ci-probe-tools.test.mjs.
net_timeout="${CI_NET_TIMEOUT_SECONDS:-180}"
net_retry_delay="${CI_NET_RETRY_DELAY_SECONDS:-5}"
bounded() {
  local step="$1" attempt
  shift
  for attempt in 1 2 3; do
    if timeout --kill-after=10 "$net_timeout" "$@"; then
      return 0
    fi
    echo "${step}: attempt ${attempt} of 3 failed or ran past ${net_timeout}s" >&2
    if [ "$attempt" -lt 3 ]; then
      sleep "$net_retry_delay"
    fi
  done
  echo "::error::${step} failed after 3 attempts of at most ${net_timeout}s each"
  return 1
}

# Pulled on its own, because `docker create` would pull it with no bound.
bounded "docker pull of the pinned ffmpeg image" docker pull --quiet "$ffmpeg_image"
# The image has no default command, so name one; the container is never started.
container="$(docker create "$ffmpeg_image" /ffmpeg)"
for tool in ffmpeg ffprobe; do
  sudo docker cp "${container}:/${tool}" "/usr/local/bin/${tool}"
done
docker rm "$container" >/dev/null
hash -r
echo "::endgroup::"

if [ "$need_exiftool" -eq 1 ]; then
  echo "::group::install exiftool ${EXIFTOOL_VERSION}"
  sudo bash "${REPO_ROOT}/scripts/install-exiftool.sh"
  hash -r
  echo "::endgroup::"
fi

for tool in exiftool ffmpeg ffprobe; do
  if ! command -v "$tool" >/dev/null; then
    echo "::error::$tool is still missing after install; the probe-backed tests would skip"
    exit 1
  fi
done

if [ "$(exiftool -ver 2>/dev/null || true)" != "$EXIFTOOL_VERSION" ]; then
  echo "::error::exiftool version $(exiftool -ver 2>/dev/null || true) != expected ${EXIFTOOL_VERSION}"
  exit 1
fi

echo "probe tools installed: exiftool $(exiftool -ver), ffmpeg $(ffmpeg -version | head -1 | awk '{print $3}')"
