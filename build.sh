#!/bin/sh
# Builds ready-to-ship distributions for all platforms into dist/ as zip archives.
#
#   ./build.sh                # version = today's date, for example 2026.11.30
#   ./build.sh 2026.12.05     # explicit version
#
# The version is set only here: it is passed to the binary at build time (-X main.version) and is used
# in the archive names. Nothing in the source code needs editing for a release.
#
# Result in dist/:
#   kelops-metrics-agent-<version>-linux-amd64.zip     binary, install.sh, kelops-metrics-agent.service, ...
#   kelops-metrics-agent-<version>-linux-arm64.zip
#   kelops-metrics-agent-<version>-windows-amd64.zip   binary, install.ps1, ...
#   kelops-metrics-agent-<version>-windows-arm64.zip
#   SHA256SUMS                                         checksums of every archive in dist/
#   VERSION                                            the version built last (for a download page or scripts)
#
# Older archives in dist/ are left in place. Requirements: go and zip; works in Linux, macOS, WSL or Git Bash.
# To add a platform (for example macOS), add it to PLATFORMS.
set -eu

cd "$(dirname "$0")"

VERSION="${1:-$(date +%Y.%m.%d)}"
PLATFORMS="linux/amd64 linux/arm64 windows/amd64 windows/arm64"

case "$VERSION" in
  ''|*[!0-9A-Za-z._-]*) echo "invalid version: $VERSION (allowed: letters, digits, . _ -)" >&2; exit 2 ;;
esac
command -v go >/dev/null 2>&1 || { echo "go is required" >&2; exit 1; }
command -v zip >/dev/null 2>&1 || { echo "zip is required" >&2; exit 1; }

STAGE=dist/.build
rm -rf "$STAGE"
mkdir -p "$STAGE"

echo "Building kelops-metrics-agent $VERSION"
for platform in $PLATFORMS; do
  os=${platform%/*}
  arch=${platform#*/}
  name="kelops-metrics-agent-$VERSION-$os-$arch"
  dir="$STAGE/$name"
  mkdir -p "$dir"

  bin=kelops-metrics-agent
  [ "$os" = windows ] && bin=kelops-metrics-agent.exe

  echo "  $os/$arch"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$dir/$bin" .

  cp config.example.yaml "$dir/"
  cp README.md "$dir/"
  mkdir -p "$dir/examples/checks.d"

  if [ "$os" = windows ]; then
    cp install.ps1 "$dir/"
    cp examples/checks.d/*.ps1 "$dir/examples/checks.d/"
  else
    cp install.sh kelops-metrics-agent.service "$dir/"
    cp examples/checks.d/*.sh "$dir/examples/checks.d/"
    chmod 0755 "$dir/install.sh" "$dir/$bin" "$dir"/examples/checks.d/*.sh
  fi

  rm -f "dist/$name.zip"
  (cd "$STAGE" && zip -qr "../$name.zip" "$name")
done
rm -rf "$STAGE"

(
  cd dist
  if command -v sha256sum >/dev/null 2>&1; then sha256sum ./*.zip | sed 's# \./# #' > SHA256SUMS
  else shasum -a 256 ./*.zip | sed 's# \./# #' > SHA256SUMS; fi
)
echo "$VERSION" > dist/VERSION

echo
echo "Done. Archives are in dist/:"
ls -1 dist/*.zip
