#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "Usage: $0 VERSION DEST_DIR" >&2
  exit 1
fi

VERSION="$1"
DEST="$2"
VERSION_NUMBER="${VERSION#v}"
TARBALL="nfpm_${VERSION_NUMBER}_Linux_x86_64.tar.gz"
BASE_URL="https://github.com/goreleaser/nfpm/releases/download/${VERSION}"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

curl -fsSL --proto '=https' --tlsv1.2 "${BASE_URL}/${TARBALL}" -o "$tmp/$TARBALL"
curl -fsSL --proto '=https' --tlsv1.2 "${BASE_URL}/checksums.txt" -o "$tmp/checksums.txt"
expected="$(awk -v name="$TARBALL" '$2 == name { print $1 }' "$tmp/checksums.txt")"
if [ -z "$expected" ]; then
  echo "missing nfpm checksum for $TARBALL" >&2
  exit 1
fi
echo "${expected}  ${TARBALL}" | (cd "$tmp" && sha256sum -c - >&2)

mkdir -p "$DEST"
tar -xzf "$tmp/$TARBALL" -C "$DEST" nfpm
chmod +x "$DEST/nfpm"
echo "$DEST"
