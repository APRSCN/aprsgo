#!/usr/bin/env bash
# Stage the exact executables used by both GitHub Releases and the image.
set -euo pipefail

if (( $# < 3 )); then
  echo 'Usage: bash scripts/build-release.sh APRSUTILS VERSION NEW_DIRECTORY [GOOS/GOARCH ...]' >&2
  exit 2
fi
server=$(cd -- "$(dirname -- "$0")/.." && pwd -P)
library=$1
if [[ $library != - ]]; then library=$(cd -- "$library" && pwd -P); fi
version=$2
if [[ ! $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z]+([.-][0-9A-Za-z]+)*)?$ || ${#version} -gt 128 ]]; then
  echo 'Expected a release version such as v1.2.3 or v1.2.3-rc.1' >&2
  exit 2
fi
test -f "$server/web/dist/index.html" || { echo 'Generate web/dist first' >&2; exit 1; }
mkdir -- "$3"
out=$(cd -- "$3" && pwd -P)
shift 3
cd -- "$server"
work=$(mktemp -d "${TMPDIR:-/tmp}/aprsgo-release.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
export GOWORK=off
if [[ $library != - ]]; then
  export GOWORK="$work/go.work"
  (cd -- "$work" && go work init "$server" "$library")
fi

make -s platforms > "$work/platforms"
if (( $# )); then
  for platform in "$@"; do
    grep -Fxq -- "$platform" "$work/platforms" || { echo 'Unsupported release platform' >&2; exit 2; }
  done
  printf '%s\n' "$@" > "$work/platforms"
fi

# Docker spells the GOARM=7 target explicitly in its manifest
sed -n -e 's|^linux/arm$|linux/arm/v7|' -e '/^linux\//p' "$work/platforms" | paste -sd, - > "$out/platforms"
mkdir "$out/assets"
cp Dockerfile deploy/docker.yaml "$out/"
cp LICENSE "$out/assets/"
cp internal/is2/aprsis2/LICENSE "$out/assets/LICENSE.aprsis2"
while IFS=/ read -r os arch; do
  name="aprsgo-$version-$os-$arch"
  if [[ $os == windows ]]; then name+=.exe; fi
  echo "Building $name"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" VERSION="$version" \
    bash scripts/build.sh --release -buildvcs=false -trimpath -o "$out/assets/$name"
done < "$work/platforms"
(cd -- "$out/assets" && sha256sum LICENSE LICENSE.aprsis2 aprsgo-* > SHA256SUMS)
