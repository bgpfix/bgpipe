#!/usr/bin/env bash
set -euo pipefail

if [ "$#" -ne 2 ]; then
  echo "Usage: $0 VERSION_TAG SHA256SUMS_FILE" >&2
  exit 1
fi

TAG="$1"
SUMS_FILE="$2"

case "$TAG" in
  v?*) VER="${TAG#v}" ;;
  *)
    echo "Error: VERSION_TAG must start with 'v' (got: $TAG)" >&2
    exit 1
    ;;
esac

if [ ! -f "$SUMS_FILE" ]; then
  echo "Error: SHA256SUMS file not found: $SUMS_FILE" >&2
  exit 1
fi

lookup_sha() {
  local target="$1"
  local sha
  sha="$(awk -v f="$target" '$2 == f { print $1; exit }' "$SUMS_FILE")"
  if [[ ! "$sha" =~ ^[0-9a-fA-F]{64}$ ]]; then
    echo "Error: missing or invalid SHA256 for '$target' in $SUMS_FILE" >&2
    exit 1
  fi
  printf '%s' "$sha"
}

SHA_DARWIN_ARM64="$(lookup_sha "bgpipe-darwin-arm64")"
SHA_DARWIN_AMD64="$(lookup_sha "bgpipe-darwin-amd64")"
SHA_LINUX_ARM64="$(lookup_sha "bgpipe-linux-arm64")"
SHA_LINUX_AMD64="$(lookup_sha "bgpipe-linux-amd64")"

BASE_URL="https://github.com/bgpfix/bgpipe/releases/download/${TAG}"

cat <<EOF
class Bgpipe < Formula
  desc "BGP reverse proxy, firewall, and pipeline processor"
  homepage "https://bgpipe.org/"
  version "${VER}"
  license "MIT"

  on_macos do
    if Hardware::CPU.arm?
      url "${BASE_URL}/bgpipe-darwin-arm64", using: :nounzip
      sha256 "${SHA_DARWIN_ARM64}"
    else
      url "${BASE_URL}/bgpipe-darwin-amd64", using: :nounzip
      sha256 "${SHA_DARWIN_AMD64}"
    end
  end

  on_linux do
    if Hardware::CPU.arm?
      url "${BASE_URL}/bgpipe-linux-arm64", using: :nounzip
      sha256 "${SHA_LINUX_ARM64}"
    else
      url "${BASE_URL}/bgpipe-linux-amd64", using: :nounzip
      sha256 "${SHA_LINUX_AMD64}"
    end
  end

  def install
    bin.install Dir["bgpipe-*"].first => "bgpipe"
  end

  test do
    assert_match version.to_s, shell_output("#{bin}/bgpipe --version")
  end
end
EOF
