#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
component=${1:-all}
case "$component" in agent|server|all) ;; *) echo "expected agent, server, or all" >&2; exit 1 ;; esac

versions=$(python3 scripts/release.py versions)
read -r agent_version server_version <<< "$versions"
mkdir -p dist
ldflags='-s -w'
if [[ -n ${PROBEX_RELEASE_PUBLIC_KEY:-} ]]; then ldflags+=" -X probex/internal/release.PublicKey=$PROBEX_RELEASE_PUBLIC_KEY"; fi
binaries=()
if [[ "$component" != agent ]]; then
  name=probex-server-linux-amd64
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -ldflags="$ldflags -X probex/internal/protocol.Version=$server_version" -o "dist/$name" ./cmd/probex-server
  binaries+=("$name")
fi
if [[ "$component" != server ]]; then
  for target in darwin-arm64 linux-amd64 linux-arm64 linux-mipsle-softfloat windows-amd64; do
    IFS=- read -r target_os target_arch target_float <<< "$target"
    name="probex-agent-$target"
    if [[ "$target_os" == windows ]]; then name+='.exe'; fi
    CGO_ENABLED=0 GOOS="$target_os" GOARCH="$target_arch" GOMIPS="${target_float:-hardfloat}" go build -trimpath -ldflags="$ldflags -X probex/internal/protocol.Version=$agent_version" -o "dist/$name" ./cmd/probex-agent
    binaries+=("$name")
  done
fi
cp README.md THIRD_PARTY_NOTICES dist/
(cd dist && sha256sum "${binaries[@]}" README.md THIRD_PARTY_NOTICES > SHA256SUMS && file "${binaries[@]}")
