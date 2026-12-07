#!/usr/bin/env bash
# Bootstrap the selected Linux amd64 Codex machine.
set -euo pipefail
cd /workspace/slop-ai-gateway
sdk=/workspace/.slop-sdk
mkdir -p "$sdk"
if [[ ! -x "$sdk/go/bin/go" ]] || [[ "$("$sdk/go/bin/go" version)" != 'go version go1.27.4 linux/amd64' ]]; then
  archive=$(mktemp)
  trap 'rm -f "$archive"' EXIT
  curl -fsSL https://go.dev/dl/go1.27.4.linux-amd64.tar.gz -o "$archive"
  echo "7226736c2339719cda28fbf3a54d71aa63bcefe376e98cef00034268dab24840  $archive" | sha256sum -c -
  tar -xzf "$archive" -C "$sdk"
fi
export PATH="$sdk/go/bin:$PATH" GOPATH="$sdk/gopath" GOMODCACHE="$sdk/mod" GOCACHE="$sdk/build-cache"
go mod download
go mod verify
npm ci --prefix web --cache "$sdk/npm" --no-audit --no-fund
npm run build --prefix web
go test -mod=readonly ./...
mkdir -p bin
go build -mod=readonly -o bin/slop-gateway ./cmd/gateway
