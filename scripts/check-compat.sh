#!/usr/bin/env bash
# Only pair, live, upgrade and soak start a second server.
set -euo pipefail

usage() {
  printf '%s\n' \
    'Usage: bash scripts/check-compat.sh suite|text|identity|perf|history APRSUTILS APRSC_SOURCE' \
    '       bash scripts/check-compat.sh pair|upgrade|live|soak APRSUTILS APRSC_BIN_DIR' >&2
  exit 2
}

[[ $# == 3 ]] || usage
mode=$1
case "$mode" in
  suite|text|identity|perf|history|pair|upgrade|live|soak) ;;
  *) usage ;;
esac
server=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd -P)
library=$(cd -- "$2" && pwd -P)
reference=$(cd -- "$3" && pwd -P)
work=$(mktemp -d "${TMPDIR:-/tmp}/aprsgo-compat.XXXXXXXX")
trap 'rm -rf -- "$work"' EXIT
export GOWORK="$work/go.work"
(cd -- "$work" && go work init "$server" "$library")
cd -- "$server"
if [[ ! -f web/dist/index.html ]]; then
  echo 'Generate the APRSGo status UI in web/ before building the server' >&2
  exit 1
fi

# All local test processes, including their mock hubs, share loopback only.
# The reference directory and the executables are always read-only.
sandbox=(docker run --rm --pull=never --network none --cap-drop ALL
  --security-opt no-new-privileges --read-only --user 65534:65534
  --tmpfs "/tmp:rw,nosuid,nodev,size=384m" --pids-limit 480
  --cpus 4 --memory 1536m --ulimit nofile=16384:16384)
image=debian:trixie-slim
if [[ $mode == pair || $mode == soak || $mode == upgrade || $mode == live ]]; then
  if [[ ! -x "$reference/aprsc" ]]; then
    echo 'Missing executable in the reference binary directory' >&2
    exit 1
  fi
  CGO_ENABLED=0 GOOS=linux go test -tags interop -c -buildvcs=false -o "$work/interop.test" ./tests/integration
  chmod 755 "$work/interop.test"
  clients=${APRSGO_TEST_CLIENTS:-1000}
  seconds=${APRSGO_TEST_SOAK_SECONDS:-1200}
  run='^Test(ServerInterop|RegionalUploads|RegionalFailover|RegionalStreamsDuringUpgrade|UpgradeThroughReleaseSymlink)$'
  timeout=480
  if [[ $mode == soak || $mode == upgrade || $mode == live ]]; then
    if [[ $mode == live ]]; then
      seconds=${APRSGO_TEST_SOAK_SECONDS:-30}
      run='^TestRegionalLiveUpgrade$'
    elif [[ $mode == upgrade ]]; then
      seconds=${APRSGO_TEST_SOAK_SECONDS:-20}
      run='^TestRegionalUpgrade$'
    else
      run='^TestRegionalSoak$'
    fi
    [[ $seconds =~ ^[1-9][0-9]{0,4}$ && $clients =~ ^[1-9][0-9]{0,3}$ ]] || usage
    (( seconds >= 5 && seconds <= 86400 && clients <= 4096 )) || usage
    timeout=$((seconds+120))
  fi
  arch=$(go env GOARCH)
  bash scripts/package-linux.sh "$library" "$arch" "$work/target.tar.gz"
  tar -xzf "$work/target.tar.gz" -C "$work"
  stage=$work/aprsgo-linux-$arch
  "${sandbox[@]}" -v "$stage:/candidate:ro" -w /tmp "$image" sh -ec '
    /candidate/aprsgo -v
    /candidate/aprsgo -y -c /candidate/tier2.example.conf
    if /candidate/aprsgo -y -tier2 -c /candidate/tier2.example.conf; then
      echo "The unconfigured example passed the regional profile" >&2
      exit 1
    fi
  '
  cp "$stage/aprsgo" "$work/next"
  "${sandbox[@]}" --add-host hub.radio.internal:127.0.0.1 \
    -v "$stage/aprsgo:/bin/aprsgo:ro" -v "$work/next:/bin/next:ro" -e APRSGO_TEST_UPGRADE_BIN=/bin/next -e APRSGO_TEST_SERVER_BIN=/bin/aprsgo \
    -v "$reference:/reference:ro" -v "$work/interop.test:/bin/aprsgo-test:ro" \
    -e LD_LIBRARY_PATH=/reference/lib -e APRSGO_TEST_APRSC_BIN=/reference/aprsc \
    -e APRSGO_TEST_TRAFFIC="${APRSGO_TEST_TRAFFIC:-status}" \
    -e GOMAXPROCS=3 -e APRSGO_TEST_CLIENTS="$clients" -e APRSGO_TEST_SOAK_SECONDS="$seconds" \
    "$image" /bin/aprsgo-test -test.v -test.timeout "${timeout}s" -test.run "$run"
  exit 0
fi

if [[ $(cat "$reference/src/VERSION") != 3.0.2 ]]; then
  echo 'The interoperability fixtures require revision 3.0.2' >&2
  exit 1
fi

# Generate temporary certificates and configuration files outside both checkouts.
fixtures=$work/tests
mkdir -p "$fixtures/web" "$fixtures/data"
cp -R "$reference/tests/"{go,cfg-aprsc,Makefile,tls-openssl.conf} "$fixtures/"
if ! make -C "$fixtures" -B tls-testcert > "$work/certs.log" 2>&1; then
  cat "$work/certs.log" >&2
  exit 1
fi

target=/bin/aprsgo
package=functional
tags=""
set --
run='.'
case "$mode" in
  suite) echo 'Running the external functional suite against APRSGo' ;;
  text)
    target=/bin/aprsgo-text
    run='^Test(IS2Disabled|IS2UpgradeWithoutIS2)$'
    ;;
  perf)
    package=perf
    run='^Test(CorepeerCPU|ClientCPU|ClientReload)$'
    clients=${APRSGO_TEST_CLIENTS:-1000}
    seconds=${APRSGO_TEST_PERF_SECONDS:-30}
    [[ $seconds =~ ^[1-9][0-9]?$ && $clients =~ ^[1-9][0-9]{0,3}$ ]] || usage
    (( seconds >= 5 && clients <= 4096 )) || usage
    set -- -nclients "$clients" -duration "${seconds}s" -rate 200
    ;;
  history)
    package=perf
    run='^TestHistoryDBFlood$'
    set -- -flood-rate 7500
    echo 'Diagnostic only. Reading the Go position limit instead of the C arena geometry.' >&2
    python3 - "$fixtures/go/perf/historydb_flood_test.go" <<'PYTHON'
import pathlib
import sys

file = pathlib.Path(sys.argv[1])
source = file.read_text()
start = source.index('capacity := statusNumber(j, "memory", "historydb_blocks_max")')
end = source.index('storetime := ', start)
if source[start:end].count("statusNumber(") != 3:
    raise SystemExit("unexpected historydb capacity calculation in the reference test")
file.write_text(source[:start] + 'capacity := statusNumber(j, "memory", "historydb_cells_max")\n\t' + source[end:])
PYTHON
    ;;
  identity)
    echo 'Diagnostic only. Changing the expected software name in a temporary test copy.' >&2
    run='^Test(IS2Upgrade|Login|IS2SCTPDeliveryOrder|IS2SCTP|UplinkMaxClients|IS2UDPPeerHandshake|SCTPListenMultihoming|SCTPDeliveryOrder)$'
    python3 - "$fixtures/go/functional" <<'PYTHON'
import pathlib
import sys

updates = 0
for file in pathlib.Path(sys.argv[1]).glob("*_test.go"):
    source = file.read_bytes()
    updates += source.count(b'"# aprsc') + source.count(b'"aprsc/"')
    modified = source.replace(b'"# aprsc', b'"# APRSGo').replace(b'"aprsc/"', b'"APRSGo/"')
    if modified != source:
        file.write_bytes(modified)
if updates != 10:
    raise SystemExit("unexpected number of software name assertions in the reference tests")
PYTHON
    ;;
esac

if [[ $package == perf ]]; then
  tags=perf
fi
CGO_ENABLED=0 GOOS=linux bash scripts/build.sh -buildvcs=false -o "$work/aprsgo"
(cd -- "$fixtures/go" && GOWORK=off CGO_ENABLED=0 GOOS=linux go test -tags "$tags" -c -o "$work/reference.test" "./$package")
printf '%s\n' '#!/bin/sh' 'exec /bin/aprsgo -no-is2 "$@"' > "$work/aprsgo-text"
chmod 755 "$work/aprsgo-text" "$work/aprsgo" "$work/reference.test"
# Extract fixtures as the unprivileged test user. No ports are published.
# $1 expands in the container shell, using the test selector passed below
# shellcheck disable=SC2016
COPYFILE_DISABLE=1 tar --format=ustar -cf - -C "$fixtures" cfg-aprsc tls-testca web data | \
  "${sandbox[@]}" -i -v "$work/aprsgo:/bin/aprsgo:ro" \
    -v "$work/aprsgo-text:/bin/aprsgo-text:ro" \
    -v "$work/reference.test:/bin/reference.test:ro" \
    -e APRSC_TESTS_DIR=/tmp/tests -e APRSC_BIN="$target" -e GOMAXPROCS=4 \
    "$image" sh -ec '
      mkdir /tmp/tests
      cd /tmp/tests
      tar -xf -
      exec /bin/reference.test -test.v -test.timeout 17m -test.parallel 3 -test.run "$@"
    ' sh "$run" "$@"
