#!/usr/bin/env bash
set -euo pipefail

if ! command -v jq >/dev/null 2>&1; then
  sudo apt-get update
  sudo apt-get install -y --no-install-recommends jq
fi

VERSION="$(git describe --tags --always --dirty 2>/dev/null || echo dev)"
go build -ldflags="-s -w -X main.BuildVersion=${VERSION}" -trimpath -o /tmp/bgpipe .
sudo install -m 0755 /tmp/bgpipe /usr/local/bin/bgpipe
rm -f /tmp/bgpipe

sudo mkdir -p /usr/local/etc/vscode-dev-containers
sudo tee /usr/local/etc/vscode-dev-containers/first-run-notice.txt >/dev/null <<'EOF'
Welcome to the bgpipe Codespace! bgpipe is built and installed in /usr/local/bin/bgpipe.

Try these right away (no routers needed):

  1. Grab 5 live BGP updates from RIPE RIS Live:
     bgpipe -o -- ris-live -- head -n 5 | jq .

  2. Stream 5 messages from the latest RIPE RIS MRT dump (no full download):
     bgpipe -o -- read https://data.ris.ripe.net/rrc01/latest-update.gz -- head -n 5 | jq .

  3. List recent RIPE RIS & RouteViews archive files via bgpkit:
     bgpipe -- bgpkit -d 15m -c rrc00,linx --dry-run

More examples (RPKI/ASPA, BGP proxy, BMP, ExaBGP, HTTP dashboard):
  https://bgpipe.org/examples/
  bgpipe -h | bgpipe <stage> -h
EOF
