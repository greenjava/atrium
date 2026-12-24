#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -lt 1 ] || [ "$#" -gt 3 ]; then
  echo "Usage: $0 VERSION [OUT_DIR] [BUILD_DATE]" >&2
  exit 1
fi

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
VERSION="${1#v}"
OUT_DIR="${2:-dist}"
BUILD_DATE="${3:-${BUILD_DATE:-$(date -u +%Y-%m-%dT%H:%M:%SZ)}}"
COMMIT="${COMMIT:-$(git -C "$REPO_ROOT" rev-parse HEAD 2>/dev/null || echo unknown)}"

if [[ ! "$VERSION" =~ ^[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$ ]]; then
  echo "Invalid release version: $VERSION" >&2
  exit 1
fi

TARGETS=(
  linux/amd64
  linux/arm64
  darwin/amd64
  darwin/arm64
  windows/amd64
  windows/arm64
)

cd "$REPO_ROOT"
if [ ! -f web/dist/index.html ]; then
  echo "web/dist/index.html is missing; run 'make web-build' first" >&2
  exit 1
fi
for required in README.md CHANGELOG.md; do
  if [ ! -f "$required" ]; then
    echo "Missing required release file: $required" >&2
    exit 1
  fi
done

mkdir -p "$OUT_DIR"
OUT_DIR="$(cd "$OUT_DIR" && pwd)"
rm -rf "$OUT_DIR"
mkdir -p "$OUT_DIR"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
epoch="${SOURCE_DATE_EPOCH:-0}"
ldflags=(
  -s -w
  "-X github.com/jwaechter/atrium/internal/platform/version.Version=${VERSION}"
  "-X github.com/jwaechter/atrium/internal/platform/version.Commit=${COMMIT}"
  "-X github.com/jwaechter/atrium/internal/platform/version.BuildDate=${BUILD_DATE}"
)

for target in "${TARGETS[@]}"; do
  os="${target%/*}"
  arch="${target#*/}"
  name="atrium_${VERSION}_${os}_${arch}"
  stage="$tmp/$name"
  binary="atrium"
  if [ "$os" = "windows" ]; then
    binary="atrium.exe"
  fi

  mkdir -p "$stage"
  echo "Building $target -> $name"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build \
    -trimpath \
    -buildvcs=true \
    -ldflags "${ldflags[*]}" \
    -o "$stage/$binary" \
    ./cmd/atrium

  cp README.md CHANGELOG.md "$stage/"
  find "$stage" -exec touch -h -d "@$epoch" {} +

  if [ "$os" = "windows" ]; then
    (cd "$tmp" && zip -9 -q -r -X "$OUT_DIR/$name.zip" "$name")
  else
    tar --sort=name --format=gnu --owner=0 --group=0 --numeric-owner \
      -C "$tmp" -cf - "$name" | gzip -9n > "$OUT_DIR/$name.tar.gz"
  fi
done

(
  cd "$OUT_DIR"
  sha256sum atrium_"${VERSION}"_*.tar.gz atrium_"${VERSION}"_*.zip \
    > "atrium_${VERSION}_checksums.txt"
  sha256sum -c "atrium_${VERSION}_checksums.txt"
)

echo "Release archives written to $OUT_DIR"
ls -lh "$OUT_DIR"
