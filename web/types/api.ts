// API response types mirroring the Go handler/api.Return* structs.

export interface ApiEnvelope<T> {
  code: number
  msg: string
  data: T
}

// Memory values are reported in MEGABYTES (float) by the Go backend, except
// the count/duration fields. Do NOT pass these to formatBytes.
export interface Memory {
  total: number // MB
  used: number // MB
  self: number // MB (this process RSS)
  total_allocated: number // MB
  current_allocated: number // MB
  malloc: number // count
  free: number // count
  heap: number // MB
  num_gc: number // count
  pause_total_sec: number // seconds
  last_gc: string
  last_pause_total_sec: number
  next_gc: number // MB
  lookups: number
}

export interface ServerInfo {
  admin: string
  email: string
  os: string
  arch: string
  id: string
  software: string
  codename: string
  version: string
  now: string
  uptime: number
  model: string
  percent: number
  memory: Memory
  goroutines: number
}

export interface OutputStats {
  send_errors: number
  dropped_packets: number
  queue_overflows: number
}
export interface QueueStats {
  name: string
  policy: string
  pending: number
  capacity: number
  dropped: number
  abandoned: number
  stopped: boolean
}
export interface Uplink {
  group: string
  state: string
  last_error: string
  queue: QueueStats
  output: OutputStats
  id: string
  mode: string
  protocol: string
  host: string
  real_addr: string
  port: number
  server_id: string
  server: string
  up: boolean
  uptime: string
  last: string
  packet_rx: number
  packet_rx_dup: number
  packet_rx_err: number
  packet_rx_rate: number
  packet_tx: number
  packet_tx_rate: number
  bytes_rx: number
  bytes_rx_rate: number
  bytes_tx: number
  bytes_tx_rate: number
}

export interface Peer {
  group: string
  protocol: string
  state: string
  connections: number
  dial_attempts: number
  last_rx: string
  last_tx: string
  last_error: string
  queue: QueueStats
  statistics: { sent_packets: number; received_packets: number; sent_bytes: number; received_bytes: number; send_errors: number; dropped_packets: number }
  name: string
  id: string
  addr: string
}

export interface Listener {
  output: OutputStats
  name: string
  mode: string
  protocol: string
  host: string
  port: number
  filter: string
  online_client: number
  peak_client: number
  packet_rx: number
  packet_rx_rate: number
  packet_tx: number
  packet_tx_rate: number
  bytes_rx: number
  bytes_rx_rate: number
  bytes_tx: number
  bytes_tx_rate: number
}

export interface ClientInfo {
  output: OutputStats
  queue: QueueStats
  at: string
  port: number
  id: string
  verified: boolean
  addr: string
  uptime: string
  last: string
  last_tx: string
  software: string
  version: string
  filter: string
  out_q: number
  msg_rcpts: number
  packet_rx: number
  packet_rx_dup: number
  packet_rx_err: number
  packet_rx_rate: number
  packet_tx: number
  packet_tx_rate: number
  bytes_rx: number
  bytes_rx_rate: number
  bytes_tx: number
  bytes_tx_rate: number
}

export interface Totals {
  clients: number
  packet_rx: number
  packet_tx: number
  bytes_rx: number
  bytes_tx: number
  packet_rx_rate: number
  packet_tx_rate: number
  bytes_rx_rate: number
  bytes_tx_rate: number
  dupes: number
  position_cache: number
}

// Status no longer carries the client list: it can be large, so it is served
// paginated by GET /api/clients (see ClientList).
export interface CacheStats {
  entries: number
  capacity: number
  evicted: number
  expired: number
  rejected: number
}

export interface Status {
  caches: Record<'positions' | 'igates' | 'dedup', CacheStats>
  server: ServerInfo
  totals: Totals
  uplink: Uplink | null
  uplinks: Uplink[]
  data_plane: { duplicates: number; subscribers: number; dropped: number; abandoned: number; overflows: number }
  peers: Peer[]
  listeners: Listener[]
}

// ClientList is one page of the connected-client list.
export interface ClientList {
  total: number
  page: number
  page_size: number
  clients: ClientInfo[]
}

// Series is a [unix seconds, value] pair list sampled once a minute. Traffic
// series carry the average per-second rate over that minute, memory carries the
// process RSS in MB. A null value marks a sample the server could not measure
// (uplink down, counter reset, sampler stalled) — charts must break the line
// there rather than draw a zero.
export type Series = [number, number | null][]

export interface Stats {
  memory: Series
  uplink_packet_rx: Series
  uplink_packet_tx: Series
  uplink_bytes_rx: Series
  uplink_bytes_tx: Series
}
