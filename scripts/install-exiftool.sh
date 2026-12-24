#!/usr/bin/env bash
# install-exiftool.sh -- install the pinned upstream ExifTool release.
# Reads EXIFTOOL_VERSION and EXIFTOOL_SHA256 from scripts/exiftool-version.env
# (next to this script), verifies the tarball SHA-256 before extraction, and
# installs the pure-Perl script and lib/ into /usr/local/share/exiftool with a
# symlink at /usr/local/bin/exiftool.
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
ENV_FILE="${SCRIPT_DIR}/exiftool-version.env"

if [ ! -f "$ENV_FILE" ]; then
  echo "error: missing version file at $ENV_FILE" >&2
  exit 1
fi

# shellcheck source=exiftool-version.env
source "$ENV_FILE"

if [ -z "${EXIFTOOL_VERSION:-}" ] || [ -z "${EXIFTOOL_SHA256:-}" ]; then
  echo "error: EXIFTOOL_VERSION and EXIFTOOL_SHA256 must be set in $ENV_FILE" >&2
  exit 1
fi

TMPDIR_ET="$(mktemp -d)"
trap 'rm -rf "$TMPDIR_ET"' EXIT

TARBALL="${TMPDIR_ET}/Image-ExifTool-${EXIFTOOL_VERSION}.tar.gz"
URL="https://sourceforge.net/projects/exiftool/files/Image-ExifTool-${EXIFTOOL_VERSION}.tar.gz/download"

# Three attempts, each bounded: a stalled mirror must not hang the caller.
if ! curl -fsSL --connect-timeout 20 --max-time 120 \
  --retry 2 --retry-delay 2 --retry-all-errors "$URL" -o "$TARBALL"; then
  echo "::error::install-exiftool: download of ExifTool ${EXIFTOOL_VERSION} failed after 3 attempts" >&2
  exit 1
fi
echo "${EXIFTOOL_SHA256}  ${TARBALL}" | sha256sum -c -

tar -xzf "$TARBALL" -C "$TMPDIR_ET"

SRC_DIR="${TMPDIR_ET}/Image-ExifTool-${EXIFTOOL_VERSION}"
INSTALL_DIR="/usr/local/share/exiftool"

rm -rf "$INSTALL_DIR"
mkdir -p "$INSTALL_DIR"
cp "${SRC_DIR}/exiftool" "${INSTALL_DIR}/exiftool"
cp -r "${SRC_DIR}/lib" "${INSTALL_DIR}/lib"
chmod 0755 "${INSTALL_DIR}/exiftool"
chmod -R a+rX "$INSTALL_DIR"
ln -sf "${INSTALL_DIR}/exiftool" /usr/local/bin/exiftool

INSTALLED_VER="$(/usr/local/bin/exiftool -ver)"
if [ "$INSTALLED_VER" != "$EXIFTOOL_VERSION" ]; then
  echo "error: installed exiftool version ${INSTALLED_VER} != expected ${EXIFTOOL_VERSION}" >&2
  exit 1
fi
