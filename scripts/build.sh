#!/usr/bin/env bash
# Resolve the version once for the binary, service packages and release files.
set -euo pipefail
cd -- "$(dirname -- "$0")/.."
version=${VERSION:-}
if [[ -z $version ]]; then
  version=$(git describe --tags --always --dirty --match 'v[0-9]*.[0-9]*.[0-9]*' \
    --match '[0-9]*.[0-9]*.[0-9]*' 2>/dev/null || echo dev)
fi
if [[ ! $version =~ ^[a-zA-Z0-9][a-zA-Z0-9._+-]{0,127}$ ]]; then
  echo 'Invalid build version' >&2
  exit 2
fi
if [[ ${1:-} == --version ]]; then
  printf '%s\n' "$version"
  exit 0
fi
flags="-X github.com/APRSCN/aprsgo/internal/meta.Version=$version"
if [[ ${1:-} == --release ]]; then
  shift
  flags="-s -w $flags"
fi
exec go build -ldflags "$flags" "$@" .
