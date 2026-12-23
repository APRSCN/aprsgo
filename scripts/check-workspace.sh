#!/usr/bin/env bash
set -euo pipefail

server_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
library_dir=${1:--}
modules=("$server_dir")
check_dir=$(mktemp -d "${TMPDIR:-/tmp}/aprsgo-check.XXXXXXXX")
trap 'rm -rf -- "$check_dir"' EXIT
export GOWORK=off

if [[ ! -f "$server_dir/web/dist/index.html" ]]; then
  echo 'Generate the server UI in web/ with pnpm install --frozen-lockfile and pnpm generate' >&2
  exit 1
fi

# A local checkout is optional. Keep any existing workspace intact.
if [[ $library_dir != - ]]; then
  library_dir=$(cd -- "$library_dir" && pwd -P)
  modules=("$library_dir" "$server_dir")
  export GOWORK="$check_dir/go.work"
  (cd -- "$check_dir" && go work init "${modules[@]}")
fi
go version
gofmt_bin="$(go env GOROOT)/bin/gofmt"
for module_dir in "${modules[@]}"; do
  (
    cd -- "$module_dir"
    go list -m
    find . \( -name .git -o -name vendor -o -name node_modules -o -name .nuxt -o -name .output -o -name release \) -prune -o \
      -type f -name '*.go' -exec "$gofmt_bin" -l {} + > "$check_dir/unformatted"
    if [[ -s "$check_dir/unformatted" ]]; then
      cat "$check_dir/unformatted" >&2
      exit 1
    fi
    go vet ./...
    go test -count=1 ./...
    go test -count=1 -race ./...
  )
done

cd -- "$server_dir"
VERSION=v0.0.0-ci bash scripts/build.sh -o "$check_dir/aprsgo"
[[ $("$check_dir/aprsgo" -v) == 'APRSGo 0.0.0-ci/'* ]]
"$check_dir/aprsgo" -y -c deploy/tier2.example.conf
if "$check_dir/aprsgo" -y -tier2 -c deploy/tier2.example.conf > "$check_dir/profile.log" 2>&1; then
  echo 'The unconfigured example unexpectedly passed the regional profile' >&2
  exit 1
fi
"$check_dir/aprsgo" -y -c config.yaml
"$check_dir/aprsgo" -y -c deploy/config.local.yaml
APRSGO_CONFIG=deploy/docker.yaml APRSGO_SERVER_ID=TESTING APRSGO_NO_IS2=true "$check_dir/aprsgo" -y
CGO_ENABLED=0 GOOS=linux go vet -tags interop ./internal/app ./tests/integration
CGO_ENABLED=0 GOOS=linux go test -c -tags interop -o "$check_dir/interop.test" ./tests/integration
arch=$(go env GOARCH)
VERSION=v0.0.0-ci bash scripts/package-linux.sh "$library_dir" "$arch" "$check_dir/server.tar.gz"
tar -xzf "$check_dir/server.tar.gz" -C "$check_dir"
stage="$check_dir/aprsgo-linux-$arch"
cmp LICENSE "$stage/LICENSE"
cmp internal/is2/aprsis2/LICENSE "$stage/LICENSE.aprsis2"
cmp deploy/aprsgo-tier2.service "$stage/aprsgo-tier2.service"
cmp deploy/tier2.example.conf "$stage/tier2.example.conf"
if [[ $(go env GOOS) == linux ]]; then
  [[ $("$stage/aprsgo" -v) == 'APRSGo 0.0.0-ci/'* ]]
  "$stage/aprsgo" -y -c "$stage/tier2.example.conf"
fi
