# APRSGo

APRSGo is an APRS-IS server written in Go. It accepts native YAML or JSON
configuration and line-oriented directives. The regional profile
adds offline checks for an APRS Tier 2 leaf server. Admission still requires
network operator agreement and deployment-specific verification.

See the [operator guide and cutover checklist](deploy/README.md) and
the [interoperability tests](scripts/check-compat.sh).

![Gopher image](https://github.com/APRSCN/aprsgo/blob/82e27b9b814a25f85a02bff88805c8a487b91213/gopher.webp?raw=true)
*Gopher image by [Ian Xia](https://www.ianxia.com), licensed under [Creative Commons 4.0 Attribution licence][cc4-by].*

## Features

- **Client ports**: TCP full-feed and client (client-defined filter) ports, with
  optional TLS, certificate login and revocation checks. Linux SCTP supports
  one-to-one connections, dual-stack multihoming and in-place upgrades. The client
  port mode is named `client` (`igate` and `userfilter` are aliases).
  `clientonly` uses the same filtering with the client-only Q policy.
- **Dupefeed**: receive-only diagnostics containing duplicates, each prefixed
  with `dup` followed by a TAB. Unique packets are not delivered on this port.
- **Packet submission** supports TCP, explicit `udpsubmit` UDP ports and HTTP
  POST. Regional send-only uploads use qAO or qAo. The default policy uses qAU for UDP and qAC for HTTP.
- **UDP downstream**: a TCP login can request `udp <port>` before its filter.
  Business packets use the paired UDP listener; control traffic stays on TCP.
- **Upstream links** support TCP, TLS and Linux SCTP with failover and
  exponential backoff. A separate `multiro` configuration receives several
  read-only feeds. A regional node has one active writable upstream.
- **IS2** supports experimental binary streams, text-to-binary negotiation,
  packet metadata, receipt history, RTT probes and signed UDP peers. Agree
  the version and transport with the remote operator before enabling a link.
- **Core peers**: UDP and TCP server-to-server links (per-peer transport, mixable
  within a group). Server links forward only unique downstream-origin traffic.
  Use UDP for standard PeerGroup links. TCP requires support at both ends.
- **Q construct**: shared ingress validation, path rewriting and loop detection,
  with regression tests for packet routing and loop prevention.
- **Filters**: the 14 standard APRS-IS filter types (`a b d e f g m o p q r s t u`),
  including position-aware `m/`, `f/` and ranged `t/`, plus runtime `#filter` updates.
- **IGate routing**: messages to heard stations are delivered regardless of filter,
  and a correspondent's next position is forwarded as a courtesy.
- **Parser**: positions (uncompressed/compressed), Mic-E, objects, items, messages,
  weather, telemetry, status, queries, NMEA and third-party traffic.
- **Connection health**: TCP keepalive on client and uplink sockets so dead idle
  peers are detected and dropped.
- **Monitoring** includes an embedded Nuxt dashboard, separate optional
  upload ports, machine-readable status, health and readiness checks.
- **Service management** includes transactional reloads, PID ownership,
  Unix service accounts, chroot and client-preserving stream upgrades.
- **Stats**: concurrent counters, sampled rates and fixed-size history buffers
  sized for 72 hours of minute samples. Live rates use an initial warmup window;
  history uses its own window and can differ from the live rate.

The reusable APRS algorithms (parser, filter, qConstruct, passcode, distance, base91,
client) live in the companion module [`aprsutils`](https://github.com/APRSCN/aprsutils);
server-only logic (listeners, links, stats, web) lives here.

## Project layout

The root `main.go` embeds `config.yaml` and the generated `web/dist` dashboard
and passes both to the application. The module root remains the build target.

| Directory | Responsibility |
| --- | --- |
| `internal/app` | CLI, service lifecycle, reloads and upgrades |
| `internal/assets` | First-run installation and dashboard file access |
| `internal/infra` | Configuration, logging, scheduling and process resources |
| `internal/network` | Client listeners, uplinks and peers |
| `internal/dataplane` | Packet admission and forwarding |
| `internal/handler` | HTTP endpoints and status data |
| `internal/meta` | Version selection and server identification |
| `tests/integration` | Process-level tests with the built server |
| `web` | Dashboard sources |
| `deploy` and `scripts` | Service templates, packaging and verification |

## Building

Use Go 1.27 or later. The dependency on `aprsutils` v1.5.0 is pinned in
`go.mod`. A standalone checkout builds without a parent workspace. CI uses
Go 1.27.5, Node.js 24 and pnpm 11.25.0.

```sh
make build
./aprsgo -v
```

`make build` generates the dashboard before compiling the server.
`make test` and `make vet` generate the dashboard if it is missing.
After `make web`, you can also use `go build .`, `go run .` or
`make build-fast`. Project comments and new identifiers use British English.
Keep published API spellings and follow the [coding standards](https://standards.gh.ink/).

### Build version

Make targets and the packaging scripts use `scripts/build.sh`. An explicit
`VERSION` takes priority. Otherwise Git supplies the nearest version tag,
commit distance and abbreviated revision, with `-dirty` for tracked changes.
A source archive without Git metadata defaults to `dev`. Direct Go builds
use the module version or revision recorded by Go when available.

```sh
bash scripts/build.sh --version
make build-fast VERSION=v1.4.0-rc.1
./aprsgo -v
```

A release tag such as `v1.4.0-rc.1` produces the version `1.4.0-rc.1` in the
CLI, client greeting, uplink login and status API. Release filenames and
container tags retain the leading `v`. No source edit is needed.

For a Linux service, use `make package-linux LINUX_ARCH=amd64 VERSION=review1`.
This produces a tar archive with a native executable, build information,
licence notices, systemd unit and example configuration. It uses the existing
UI bundle, refreshing it only if missing. Select a new version for each build.
The older multi-platform `release` target uses GoPE on Unix. The service
upgrade tests cover native Go binaries. Distribute both licence files with
each binary.

## Running

```sh
# Local traffic only, with the supplied acceptance profile
./aprsgo -c deploy/config.local.yaml

# Check a directive file without binding ports or connecting to a hub
./aprsgo -y -c /path/to/server.conf
./aprsgo -y -tier2 -c /path/to/server.conf
```

With no `-c` or `APRSGO_CONFIG`, APRSGo creates missing `config.yaml` and `static/` files on
first use. The template binds loopback, limits connections and has no uplink.
An existing `config_debug.yaml` takes precedence and enables debug logging.
An explicit path selects one file and leaves the working directory untouched
during configuration loading. Paths are relative to the working directory.
An existing `static/` takes precedence over the embedded dashboard. Back up
customisations and move the old directory aside before updating the UI.

## Docker

The [container profile](deploy/docker.yaml) serves TCP clients on port 14580
and the status UI on 14501. It logs to stdout and starts with no uplinks, peers
or HTTP upload listener. Inside the container the listeners bind all IPv4
interfaces. This example publishes them only on the host's loopback interface.

```sh
docker run --rm --read-only --name aprsgo \
  -p 127.0.0.1:14580:14580 -p 127.0.0.1:14501:14501 \
  -e APRSGO_SERVER_ID=TESTING -e APRSGO_SERVER_MAX_CLIENTS=256 \
  -e APRSGO_ADMIN_NAME='Local operator' \
  ghcr.io/aprscn/aprsgo:latest
```

Open [the dashboard](http://127.0.0.1:14501/) or check `/healthz`. Use a
version tag for repeatable deployments. Pass `-y` after the image name for
an offline configuration check. To supply your own base file, bind mount it
read-only at `/etc/aprsgo/config.yaml`, or mount a directory and set
`APRSGO_CONFIG` to the file inside it. The process runs as UID and GID 65532.
Make mounted secrets and certificates readable by this account. Set a unique
server ID and agree on the upstream endpoints before joining a network.

## Environment variables

Startup, `-y` and reload use the same configuration checks. Command-line
options take precedence over environment variables, which override the
selected YAML, JSON or directive file. `APRSGO_CONFIG` selects the file like `-c`.
`APRSGO_TIER2` and `APRSGO_NO_IS2` set the corresponding startup switches.
Explicit `-tier2=false` or `-no-is2=false` overrides these switches.

For native fields prefix the uppercase configuration path with `APRSGO_` and
replace dots with underscores. Use the native field names even with a directive
file. Strings are literal, integers are decimal and booleans accept `true`,
`false`, `1` or `0`. A present empty string clears a string setting. The
normal validation rules still apply.

| Setting | Example environment assignment |
| --- | --- |
| Server and contacts | `APRSGO_SERVER_ID=TESTING`, `APRSGO_ADMIN_EMAIL=operator@example.org` |
| Publish the operator email address | `APRSGO_SERVER_SHOW_EMAIL=true` |
| Logging | `APRSGO_LOG_LEVEL=info`, `APRSGO_LOG_OUTPUT=stdout` |
| First listener | `APRSGO_SERVER_LISTENERS_0_PORT=14581` |
| Container status port | `APRSGO_SERVER_HTTP_STATUS_0_PORT=14502` |
| Combined native status port | `APRSGO_SERVER_STATUS_PORT=14502` |
| Login policy | `APRSGO_SERVER_DISALLOW_UNVERIFIED=true` |
| Callsign list | `APRSGO_SERVER_DISALLOW_LOGIN_CALL='["BLOCK*"]'` |
| Upstream list | `APRSGO_SERVER_UPLINKS='[{"name":"primary","mode":"full","protocol":"tcp","host":"hub.example.org","port":10152}]'` |
| Uplink passcode | `APRSGO_SERVER_PASSCODE_FILE=/run/secrets/passcode` |
| Peer keys | `APRSGO_SERVER_PEER_KEYS_FILE=/run/secrets/peer-keys.json` |

A JSON array or object replaces the entire collection. Use `[]` or `{}` to
clear it. Zero-based overrides apply afterwards to existing objects, including
nested peers such as `APRSGO_SERVER_PEERGROUPS_0_PEERS_0_HOST`. Unknown
fields under `APRSGO_SERVER_`, `APRSGO_ADMIN_` and `APRSGO_LOG_`, missing
indices and malformed values fail the load. Keep combined `status` and separate
`http_status` or `http_upload` endpoints mutually exclusive.

For `APRSGO_SERVER_PASSCODE` and `APRSGO_SERVER_PEER_KEYS` prefer the
`_FILE` forms above. Supply either the value or the file for each setting.
Files contain a decimal passcode or a JSON object mapping key IDs to strings,
respectively, with an optional final newline and a 64 KiB limit. Mount a
directory to rotate keys and signal `SIGHUP` to reread the files. A failed
reload retains the active configuration. Recreate the container to change its
environment.

## Configuration

See [native settings](config.yaml) and the [regional template](deploy/tier2.example.conf).
Files ending in `.yaml`, `.yml` or `.json` use the native schema. Other explicit
paths use line-oriented directives. Unknown settings fail validation. The regional
template deliberately fails `-tier2` until the identity, contact, bind address
and assigned hub are supplied. Keep `-tier2` on the service command line to
check every reload. On Unix the regional preflight also compares `FileLimit`
with the current hard limit without changing the process limits. Run it under
the service manager's limits. It cannot verify DNS or network reachability.

| Option | Purpose |
| --- | --- |
| `-c path`, `-y`, `-v` | Choose the configuration, perform an offline check or display the version |
| `-tier2` | Require a client filter port, status endpoint, protocol A, verified traffic and one full-feed failover group |
| `-no-is2` | Disable negotiation and reject explicit IS2 links and peer keys |
| `-n name`, `-p path` | Name an instance or set a locked PID file |
| `-e level`, `-o output`, `-r dir` | Select log level, `file`, `stderr`, `stdout` or `syslog` output and file directory |
| `-u user`, `-t root`, `-f` | On Unix, drop privileges, change root and optionally detach after readiness |

On Unix, directive mode and `-tier2` require an unprivileged service account. When starting as
root, use `-u`. A service manager can set the user directly. On `SIGHUP` or
`SIGUSR1` the server prepares the new resources before switching. HTTP ports
can change. Existing sessions on retained ports keep their login and filter
state. Restart to change log output, file limit or run directory. In directive
and regional modes, changing the server ID also requires a restart. Check the logs after a TLS credential rotation. Compatible
listeners may retain the previous complete TLS context on a failed reload.
A failed switch from plaintext to TLS closes the affected port.

Buffer settings (`buff_size`, `ibuf_size`, `obuf_size`) use KiB. A text
reader uses 16–8194 bytes of input buffering. The output budget covers queued
wire bytes and the write in progress. A separate entry cap and a bounded
distribution queue also apply. These per-session limits exclude parser,
history, TLS and transport state. A zero client cap is unlimited in YAML.
Directive defaults allow 1000 clients overall and 500 per stream port.
Select explicit tested limits.

Local unverified clients may receive filtered feeds and update only their own
session's `m/` position. Their uploads never relay. `disallow_unverified` also
rejects transit `TCPXX`/`qAX` traffic and suppresses the invalid-login reply for
local unverified uploads. Setting it to false does not enable unverified relay.

APRS content may use 510 bytes before CRLF. With line-oriented directives the input
minimum is eight bytes and the rewritten packet must fit in 509 bytes. Login
and control lines are limited to 8192 bytes, filters to 7680 bytes and 384
clauses, and third-party encapsulation to eight levels. Native invalid updates
preserve the previous filter. In directive mode only accepted client clauses
become active. The limits apply to the full request. A fixed port filter is
always strict. Normal text mode discards a NUL-containing line through its
terminator. An overlong control line closes the session.

Filters can also be changed with an APRS message to `SERVER` from the session's
own callsign: `filter <rules>`, `filter?`, or `filter default`. Replies and ACKs
stay on that session; relayed or nested commands cannot change its settings.
Both verified and receive-only logins can manage their own filters. A new
session's `m/` filter can use the login's cached shared position until the client
provides its own position.

After generating `web/dist`, run `bash scripts/check-workspace.sh` to check
formatting, vet, tests, race detection, version injection and Linux packaging.
Pass `../aprsutils` as the first argument to test a library checkout in a
temporary workspace. Integration tests launch a real executable. Set
`APRSGO_TEST_SERVER_BIN` to its absolute path to test an existing build.

## GitHub Actions and releases

Both repositories test pushes and pull requests. The server workflow builds
the status UI, checks out the library tag from `go.mod` and tests both modules.
The `APRSUTILS_REF` repository variable or the `aprsutils_ref` input can
select a different library revision for paired builds. Release notes record
the actual library commit.

A new version tag such as `v1.4.0` triggers publication after all checks pass.
A bare `1.4.0` tag also produces `v1.4.0` filenames and a `v1.4.0` image tag.
Prereleases such as `v1.4.0-rc.1` stay off `latest`. Other tags only run
verification. The publish job uses `GITHUB_TOKEN` with `contents: write` and
`packages: write`. The repository needs write access to its GHCR package.

- `make -s platforms` lists the 25 native targets. GitHub receives the
  executables, both licences and `SHA256SUMS`. Windows filenames end in `.exe`.
- The GHCR manifest uses the same ten Linux binaries, including ARMv7.
  The latest stable GitHub Release also receives the `latest` image tag.
- The title and server version follow the tag and the current release codename.
  Use an annotated tag for hand-written release notes. Lightweight tags use
  commit subjects since the preceding stable version.

If publication fails before the GitHub Release is created, keep the tag.
In **Actions → APRSGo tests and releases → Run workflow**, select the default
branch, enter the original tag in `release_tag` and leave `aprsutils_ref`
empty. This uses the current workflow to test and build the tagged source.
It stops if the tag changes or a release already exists. Leaving `release_tag`
empty runs verification only.

To test the build locally after generating `web/dist`, use a new output
directory outside the repository. Omit `linux/amd64 linux/arm64` to build
every target. The first argument `-` uses `go.mod`. A local library directory
can be supplied for paired builds. The Dockerfile consumes the staged directory.

```sh
out=$(mktemp -d)/bundle
bash scripts/build-release.sh - v1.4.0 "$out" linux/amd64 linux/arm64
docker buildx build --platform "$(cat "$out/platforms")" --build-arg VERSION=v1.4.0 \
  --output "type=oci,dest=$out/../aprsgo.oci.tar" "$out"
```

## HTTP API

`server.status` combines both roles in native configuration. Use separate
`http_status` and `http_upload` endpoints, or the `HTTPStatus` and `HTTPUpload`
directives, to publish monitoring independently of uploads.

The dashboard shows `admin.name` by default and keeps `admin.email` private.
To publish the address on the dashboard, `/api/status` and `/status.json`,
set `show_email: true` under `server` in YAML or use
`HTTPStatusOptions ShowEmail=1` in a directive file. Reload the configuration
after editing the file.

Send a login line with a valid passcode followed by the packet lines. HTTP
requires `application/octet-stream`. The last packet may omit its terminator.
With `-tier2`, [send-only uploads](https://www.aprs-is.net/SendOnlyPorts.aspx)
carry qAO for a local or indirect packet and qAo for an RF gate identified
by the same login. HTTP in this mode also accepts gzip. Encoded and decoded
request bodies are each limited to 4096 bytes. Invalid compressed streams
are rejected before any lines are sent to the forwarding path.

| Method | Path           | Description                          |
|--------|----------------|--------------------------------------|
| GET    | `/healthz`, `/api/ping` | Local HTTP liveness |
| GET    | `/readyz` | HTTP 503 if a required feed is unavailable or client capacity is exhausted |
| GET    | `/status.json` | Server, links, visible clients, traffic, errors, cache limits, Go heap and alarms |
| GET    | `/counterdata` | Named counter history using `StatsInterval` |
| GET    | `/strings?lang=en` | Minimal status title in `en` or `zh` |
| GET    | `/api/status`  | Server / uplink / listeners          |
| GET    | `/api/clients` | Connected clients, paginated (`page`, `page_size` ≤ 500, default 20; `sort`, `order=asc\|desc`; default sort `uptime asc` for a stable order) |
| GET    | `/api/stats`   | Time-series statistics (minute averages; `null` = no data) |
| POST   | `/` `/api/submit` | APRS packet submit (octet-stream) |
| GET    | `/`            | Web status dashboard                 |

## Queue policy and link status

Client distribution and output queues are bounded. If either fills, the client
session closes and pending output is discarded. Uplink distribution overflow
also closes that session; its group manager selects the next target. Neither
path replays the lost packets after reconnecting.
A stream packet is excluded from its originating session's distribution queue before
admission, so a transmitter cannot overflow its own queue with reflected copies.

Each core peer has its own bounded distribution queue and sender. A full peer
queue rejects the newest eligible packet and increments its drop counter. A
TCP write failure closes that connection; a packet with no connected TCP peer
is counted as dropped. UDP writes are best-effort. Socket write deadlines are
30 seconds for downstream TCP, 5 seconds for uplink output, 10 seconds for TCP
peers and 1 second for UDP output. A successful write means the local transport accepted the bytes;
it does not acknowledge remote application receipt.

`GET /api/status` returns all configured uplink groups under `uplinks`, sorted
by group name. The legacy `uplink` field is populated only when there is exactly
one group. Each group reports its current target, state, counters and most recent
error; its counters cover all target attempts in that manager lifetime. Peer
entries include transport, connection count, last RX/TX, counters and queue
losses. UDP state is `connectionless`; configured presence is not a liveness test.
Group/peer counters reset when their manager is replaced by configuration reload;
the process-wide bus counters survive reload.

`queue.dropped` counts rejected subscriber copies; `queue.abandoned` counts
queued copies discarded on stop. Client bus copies have not yet passed their
session filter, so these are not a count of matched packets lost. Peer/uplink
queues contain only relay-eligible downstream packets. `output.send_errors`
counts failed writes, `output.dropped_packets` counts business output rejected,
failed or discarded, and `output.queue_overflows` counts output admission
failures. These categories overlap where a failed write also loses a packet.
Client output diagnostics belong to its TCP session/listener, including a
failed associated UDP write. Successful UDP traffic belongs to its UDP listener.

TCP byte counters include actual framing/control bytes and partial I/O; with
TLS they count decrypted application bytes. UDP counters count payload bytes.
Only complete business writes increase TX packet totals. `msg_rcpts` also waits
for a complete write. Courtesy positions are reserved in accepted queue order;
a failed write terminates the session before later reservations can be sent.
`data_plane` exposes process totals for subscriber overflow/discard and duplicate
classification. Dashboard traffic totals and history charts cover uplinks;
peer and downstream fan-out traffic have separate counters.

Live rates publish a partial first window after ten seconds, then update when
each minute window closes. History samples counter deltas on an independent
minute schedule; a sample is `null` if no uplink is up at that instant or the
sampling delay exceeds two minutes. It does not prove continuous connectivity
throughout that window. History timestamps are converted from monotonic time
using the current wall-clock offset, so clock adjustments can shift timestamps
returned by later API reads while preserving sample spacing and order.

## Upgrades on Unix

With `-tier2`, line-oriented directives or an explicit PID file, `SIGUSR2` checks the replacement
binary against the active configuration, pauses session input, drains writers
and executes the new image with the same PID. A private unlinked file in
`RunDir` (the system temporary directory when unset) transfers up to 128 MiB. Logged-in plaintext TCP and
Linux SCTP sessions can retain filters, partial input, heard stations, courtesy
reservations and IS2 state. In `-tier2` mode, the active unencrypted TCP or
SCTP uplink also transfers, including IS2, pending input and the current
failover target. TLS, pending logins and non-regional uplinks reconnect.
Regional and native in-place restarts retain the duplicate window. Directive mode without
`-tier2` resets the window. If `RunDir` is configured, `liveupgrade.json.old`
contains the PID and transfer counts only. Allow for client reconnections on the first migration.

Native configuration without either `-tier2` or `-p` uses the older fork-and-activate handoff.
The old process waits for the replacement to prepare its listeners before
activation. This path does not transfer existing sessions. Monitor the
replacement's upstream readiness separately. See the [deployment guide](deploy/README.md)
for release symlinks, preflight and rollback.

## UDP listener modes

A UDP listener in `client`, `igate`, `userfilter`, `clientonly`, `fullfeed` or
`dupefeed` mode supplies a TCP client's downstream feed. Configure it on the same local address and port
as the TCP listener. The login's `udp <1024..65535>` option selects the destination
port on that TCP connection's source IP. The TCP session owns the login, filters
and lifetime; unverified read-only logins may receive the feed. Packets are one
UDP datagram each without CRLF; logresp and keepalives remain on TCP. If a matching
UDP service is unavailable, the server reports it and keeps delivery on TCP.
UDP payloads are unencrypted, including when the control connection uses TLS.

Use `mode: udpsubmit` with `protocol: udp` for connectionless authenticated uploads.
Downstream sockets discard incoming UDP traffic; submit sockets do not supply
client feeds. Existing configurations that used a `client`/`fullfeed` UDP port
for uploads must change that port to `udpsubmit`.

## Cache limits and capacity planning

Caches have fixed entry limits, independent of `buff_size`:

| Cache | Capacity | Retention | When full |
| --- | ---: | --- | --- |
| Shared positions | 250,000 stations/objects | Native 48 h, directive and regional modes 24 h by default | Evict the oldest update |
| Shared IGate entry history | 50,000 | 1 hour since update | Evict the oldest update |
| Per-session heard / courtesy | 4,096 each | 3 hours / 30 minutes | Evict the oldest update |
| Shared dedup | 350,000 canonical and corruption-variant keys combined | 30 seconds | Reject new traffic requiring more keys |

At 90% occupancy the position cache caps retention at one hour. It restores
the configured lifetime at 80% or less, without reviving expired entries.
`historydb.storetime` in `/status.json` reports the effective lifetime in seconds.

Lookups do not extend these windows. Dedup never evicts a live key to admit
new traffic. Reservations include all corruption variants atomically; rejected
packets cannot update shared position/IGate history or enter distribution.
Duplicate arrivals do not extend the original canonical key's window; a
new packet may refresh a stored corruption variant. Expired entries remain
in entry counts until cleanup or the next update/admission removes them.

The `caches` object returned by `/api/status` exposes `entries`, `capacity`, `evicted`, `expired`, and
`rejected` for positions, igates and dedup. `server.goroutines` is a current
process count. Entry counts are not byte measurements. A submit containing no
accepted packets and at least one capacity rejection returns HTTP 503; a batch
with any accepted packet retains the existing HTTP 200 behaviour. Such batches are non-atomic.

Set an explicit `max_clients` and test the intended workload. Budget for
per-session heard and courtesy sets, connection buffers and delivery queues.
The [regional load tests](tests/integration/regional_linux_test.go) exercise a sustained feed
and in-place upgrades with a separate hub on an isolated network.

## Protocol sources

The IS2 schema and Go binding in `internal/is2/aprsis2` come from `src` and
`tests/go/internal/aprsis2` in the [upstream revision](https://github.com/hessu/aprsc/tree/8967912e4c74ae5caab448858e03fb3caa05c45a).
Only trailing whitespace was normalised in the schema. The
[original licence](internal/is2/aprsis2/LICENSE) accompanies binary releases.

## Contributors
[![Contributors](https://contrib.rocks/image?repo=APRSCN/aprsgo)](https://github.com/APRSCN/aprsgo/graphs/contributors)

## Star trends
[![Stargazers over time](https://starchart.cc/APRSCN/aprsgo.svg?variant=adaptive)](https://starchart.cc/APRSCN/aprsgo)

[cc4-by]: https://creativecommons.org/licenses/by/4.0/
