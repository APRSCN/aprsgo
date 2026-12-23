#!/usr/bin/env bash
# Build a native Linux executable for service managers and in-place upgrades.
# The destination is created once. No service is installed or started.
set -euo pipefail

if [[ $# != 3 ]]; then
  echo 'Usage: bash scripts/package-linux.sh APRSUTILS GOARCH OUTPUT.tar.gz' >&2
  exit 2
fi
server=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
library=$1
arch=$2
output=$3
if ! go tool dist list | grep -Fx "linux/$arch" >/dev/null; then
  echo 'Unsupported Linux architecture' >&2
  exit 2
fi
if [[ -e "$output" || -L "$output" ]]; then
  echo 'Choose a new output path to preserve the previous build' >&2
  exit 1
fi
if [[ ! -f "$server/web/dist/index.html" ]]; then
  echo 'Generate the APRSGo status UI in web/ before packaging' >&2
  exit 1
fi

dest=$(cd -- "$(dirname -- "$output")" && pwd -P)
work=$(mktemp -d "$dest/.aprsgo-linux.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
export GOWORK=off
if [[ $library != - ]]; then
  library=$(cd -- "$library" && pwd -P)
  export GOWORK="$work/go.work"
  (cd -- "$work" && go work init "$server" "$library")
fi
stage=$work/aprsgo-linux-$arch
mkdir -- "$stage"
(
  cd -- "$server"
  CGO_ENABLED=0 GOOS=linux GOARCH="$arch" bash scripts/build.sh -buildvcs=false -trimpath -o "$stage/aprsgo"
  cp LICENSE deploy/{aprsgo-tier2.service,tier2.example.conf,README.md} "$stage/"
  cp internal/is2/aprsis2/LICENSE "$stage/LICENSE.aprsis2"
)
(
  cd -- "$stage"
  go version -m aprsgo > BUILDINFO
)
COPYFILE_DISABLE=1 tar --format=ustar -czf "$work/package.tar.gz" -C "$work" "aprsgo-linux-$arch"
ln -- "$work/package.tar.gz" "$output"
printf 'Created %s\n' "$output"
