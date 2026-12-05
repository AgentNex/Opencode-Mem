#!/bin/sh
# One-line install: curl -fsSL https://raw.githubusercontent.com/AgentNex/Opencode-Mem/main/install.sh | sh
# Downloads the latest opencode-mem release for this platform, verifies its checksum and
# installs it to $PREFIX/bin on Termux, else ~/.local/bin (or $OPENCODE_MEM_INSTALL_DIR).
set -eu

REPO="AgentNex/Opencode-Mem"
VERSION="${OPENCODE_MEM_VERSION:-}"   # empty = latest release

say() { printf '%s\n' "$*" >&2; }
die() { say "opencode-mem install: $*"; exit 1; }

command -v curl >/dev/null 2>&1 || die "curl is required (pkg install curl)"

# Termux (Android) must get the android build: a linux-targeted Go binary dies
# under Android seccomp (SIGSYS on faccessat2) when it resolves the project.
is_termux=0
case "${PREFIX:-}" in
  *com.termux*) is_termux=1 ;;
esac
if [ -n "${ANDROID_ROOT:-}" ]; then
  is_termux=1
fi

os=$(uname -s)
case "$os" in
  Linux)
    if [ "$is_termux" = 1 ]; then os=android; else os=linux; fi
    ;;
  Darwin) os=darwin ;;
  *) die "unsupported OS: $os (build from source instead)" ;;
esac

arch=$(uname -m)
case "$arch" in
  aarch64|arm64) arch=arm64 ;;
  x86_64|amd64)  arch=amd64 ;;
  *) die "unsupported architecture: $arch (build from source instead)" ;;
esac

if [ -n "$VERSION" ]; then
  base="https://github.com/$REPO/releases/download/$VERSION"
else
  base="https://github.com/$REPO/releases/latest/download"
fi
asset="opencode-mem_${os}_${arch}.tar.gz"

tmp=$(mktemp -d "${TMPDIR:-/tmp}/opencode-mem-install.XXXXXX")
trap 'rm -rf "$tmp"' EXIT INT TERM

say "downloading $asset"
if ! curl -fsSL -o "$tmp/$asset" "$base/$asset"; then
  if [ "$os" = android ]; then
    die "no android build for $arch: $base/$asset is missing (Termux on arm64 uses the android/arm64 build; build from source on other ABIs)"
  fi
  die "download failed: $base/$asset"
fi
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || die "download failed: $base/checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
  check="sha256sum -c"
elif command -v shasum >/dev/null 2>&1; then
  check="shasum -a 256 -c"
else
  die "need sha256sum or shasum to verify the download"
fi
( cd "$tmp" && grep " $asset\$" checksums.txt > "$asset.sha256" && $check "$asset.sha256" >/dev/null ) \
  || die "checksum verification failed for $asset"

tar -xzf "$tmp/$asset" -C "$tmp" opencode-mem

if [ -n "${OPENCODE_MEM_INSTALL_DIR:-}" ]; then
  dest="$OPENCODE_MEM_INSTALL_DIR"
elif [ -n "${PREFIX:-}" ] && [ -d "$PREFIX/bin" ]; then
  dest="$PREFIX/bin"      # Termux
else
  dest="$HOME/.local/bin"
fi
mkdir -p "$dest"
install -m 0755 "$tmp/opencode-mem" "$dest/opencode-mem"

say "installed $dest/opencode-mem"
case ":$PATH:" in
  *":$dest:"*) ;;
  *) say "note: add $dest to PATH" ;;
esac
say "next: opencode-mem init && opencode-mem doctor"
