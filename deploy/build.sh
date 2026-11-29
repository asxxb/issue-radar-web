#!/bin/sh
# Only needed on ARM servers, or after changing the code. Ubuntu/Debian:
#   sudo apt install golang-go gcc libsqlite3-dev
set -eu
cd "$(dirname "$0")/.."
CGO_ENABLED=1 GOFLAGS=-mod=mod GOPROXY=off GOTOOLCHAIN=local go build -p 1 -tags libsqlite3 -ldflags '-s -w' -o issue-radar .
echo built ./issue-radar
