#!/usr/bin/env bash
set -euo pipefail
cd -- "$(dirname -- "$0")"

arch="${GOARCH:-amd64}"
client_id="${TWITCH_LIVE_CLIENT_ID:-}"
mkdir -p dist

CGO_ENABLED=0 GOOS=linux GOARCH="${arch}" go build \
	-trimpath \
	-buildvcs=false \
	-ldflags="-s -w -X main.defaultTwitchOAuthClientID=${client_id}" \
	-o "dist/TwitchLiveNotifier-linux-${arch}" .

ls -lh "dist/TwitchLiveNotifier-linux-${arch}"
