package api

import (
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/system"

	"github.com/APRSCN/aprsutils/client"
)

// ReturnServer describes server identity and the latest system sample.
type ReturnServer struct {
	Admin      string        `json:"admin"`
	Email      string        `json:"email"`
	OS         string        `json:"os"`
	Arch       string        `json:"arch"`
	ID         string        `json:"id"`
	Software   string        `json:"software"` // program name, e.g. "APRSGo"
	Codename   string        `json:"codename"` // release codename, e.g. "Ampere"
	Version    string        `json:"version"`  // numeric version, e.g. "1.0.0"
	Now        time.Time     `json:"now"`
	Uptime     float64       `json:"uptime"`
	Model      string        `json:"model"`
	Percent    float64       `json:"percent"`
	Memory     system.Memory `json:"memory"`
	Goroutines int           `json:"goroutines"`
}

// ReturnUplink describes one uplink group and its current target.
type ReturnUplink struct {
	Group        string          `json:"group"`
	State        string          `json:"state"`
	LastError    string          `json:"last_error"`
	Queue        ReturnQueue     `json:"queue"`
	Output       ReturnOutput    `json:"output"`
	ID           string          `json:"id"`
	Mode         client.Mode     `json:"mode"`
	Protocol     client.Protocol `json:"protocol"`
	Host         string          `json:"host"`      // configured hostname
	RealAddr     string          `json:"real_addr"` // resolved remote IP:port
	Port         int             `json:"port"`
	ServerID     string          `json:"server_id"` // upstream server callsign
	Server       string          `json:"server"`    // upstream software banner
	Up           bool            `json:"up"`
	Uptime       time.Time       `json:"uptime"`
	Last         time.Time       `json:"last"`
	PacketRX     uint64          `json:"packet_rx"`
	PacketRXDup  uint64          `json:"packet_rx_dup"`
	PacketRXErr  uint64          `json:"packet_rx_err"`
	PacketRXRate float64         `json:"packet_rx_rate"`
	PacketTX     uint64          `json:"packet_tx"`
	PacketTXRate float64         `json:"packet_tx_rate"`
	BytesRX      uint64          `json:"bytes_rx"`
	BytesRXRate  float64         `json:"bytes_rx_rate"`
	BytesTX      uint64          `json:"bytes_tx"`
	BytesTXRate  float64         `json:"bytes_tx_rate"`
}

// ReturnPeer is core-peer info. A peer is a symmetric two-way server link.
type ReturnPeer struct {
	Group        string             `json:"group"`
	Protocol     string             `json:"protocol"`
	State        string             `json:"state"`
	Connections  int                `json:"connections"`
	DialAttempts uint64             `json:"dial_attempts"`
	LastRX       time.Time          `json:"last_rx"`
	LastTX       time.Time          `json:"last_tx"`
	LastError    string             `json:"last_error"`
	Statistics   metrics.Statistics `json:"statistics"`
	Queue        ReturnQueue        `json:"queue"`
	Name         string             `json:"name"`
	ID           string             `json:"id"`
	Addr         string             `json:"addr"`
}

// ReturnListener describes one configured port and its counters.
type ReturnListener struct {
	Output       ReturnOutput `json:"output"`
	Name         string       `json:"name"`
	Mode         string       `json:"mode"`
	Protocol     string       `json:"protocol"`
	Host         string       `json:"host"`
	Port         int          `json:"port"`
	Filter       string       `json:"filter"`
	OnlineClient int          `json:"online_client"`
	PeakClient   int          `json:"peak_client"`
	PacketRX     uint64       `json:"packet_rx"`
	PacketRXRate float64      `json:"packet_rx_rate"`
	PacketTX     uint64       `json:"packet_tx"`
	PacketTXRate float64      `json:"packet_tx_rate"`
	BytesRX      uint64       `json:"bytes_rx"`
	BytesRXRate  float64      `json:"bytes_rx_rate"`
	BytesTX      uint64       `json:"bytes_tx"`
	BytesTXRate  float64      `json:"bytes_tx_rate"`
}

// ReturnClient describes one connected session.
type ReturnClient struct {
	Output       ReturnOutput `json:"output"`
	Queue        ReturnQueue  `json:"queue"`
	UDPPort      uint16       `json:"udp_port,omitempty"`
	At           string       `json:"at"`
	Port         int          `json:"port"`
	ID           string       `json:"id"`
	Verified     bool         `json:"verified"`
	Addr         string       `json:"addr"`
	Uptime       time.Time    `json:"uptime"`
	Last         time.Time    `json:"last"`    // last received from the client
	LastTX       time.Time    `json:"last_tx"` // last sent to the client
	Software     string       `json:"software"`
	Version      string       `json:"version"`
	Filter       string       `json:"filter"`
	OutQ         int          `json:"out_q"`     // bytes queued for delivery
	MsgRcpts     int          `json:"msg_rcpts"` // text messages delivered to this client
	PacketRX     uint64       `json:"packet_rx"`
	PacketRXDup  uint64       `json:"packet_rx_dup"`
	PacketRXErr  uint64       `json:"packet_rx_err"`
	PacketRXRate float64      `json:"packet_rx_rate"`
	PacketTX     uint64       `json:"packet_tx"`
	PacketTXRate float64      `json:"packet_tx_rate"`
	BytesRX      uint64       `json:"bytes_rx"`
	BytesRXRate  float64      `json:"bytes_rx_rate"`
	BytesTX      uint64       `json:"bytes_tx"`
	BytesTXRate  float64      `json:"bytes_tx_rate"`
}

// ReturnClientList is one page of the connected-client list, in a stable
// caller-requested order.
type ReturnClientList struct {
	Total    int             `json:"total"`     // clients across all pages
	Page     int             `json:"page"`      // 1-based page number
	PageSize int             `json:"page_size"` // rows per page
	Clients  []*ReturnClient `json:"clients"`
}

// ReturnTotals combines client/cache counts with process-wide uplink traffic.
type ReturnTotals struct {
	// Current downstream sessions.
	Clients int `json:"clients"`

	// Cumulative packet/byte counters across uplink groups.
	PacketRX uint64 `json:"packet_rx"`
	PacketTX uint64 `json:"packet_tx"`
	BytesRX  uint64 `json:"bytes_rx"`
	BytesTX  uint64 `json:"bytes_tx"`

	// Uplink rates from metrics.Counters, including its initial warmup window.
	PacketRXRate float64 `json:"packet_rx_rate"`
	PacketTXRate float64 `json:"packet_tx_rate"`
	BytesRXRate  float64 `json:"bytes_rx_rate"`
	BytesTXRate  float64 `json:"bytes_tx_rate"`

	// Duplicates classified by the shared data plane across all inputs.
	Dupes uint64 `json:"dupes"`

	// Shared station position-cache size.
	PositionCache int `json:"position_cache"`
}

// ReturnStatus is the /api/status payload. Sessions are paginated separately
// by /api/clients.
type ReturnStatus struct {
	Caches    map[string]ReturnCache `json:"caches"`
	DataPlane ReturnDataPlane        `json:"data_plane"`
	Uplinks   []*ReturnUplink        `json:"uplinks"`
	Server    ReturnServer           `json:"server"`
	Totals    ReturnTotals           `json:"totals"`
	Uplink    *ReturnUplink          `json:"uplink"`
	Peers     []*ReturnPeer          `json:"peers"`
	Listeners []*ReturnListener      `json:"listeners"`
}

// ReturnCache reports the occupancy and limits of one bounded cache.
type ReturnCache struct {
	Entries  int    `json:"entries"`
	Capacity int    `json:"capacity"`
	Evicted  uint64 `json:"evicted"`
	Expired  uint64 `json:"expired"`
	Rejected uint64 `json:"rejected"`
}

// ReturnOutput counts failed writes and business packets that were not written.
type ReturnOutput struct {
	SendErrors     uint64 `json:"send_errors"`
	DroppedPackets uint64 `json:"dropped_packets"`
	QueueOverflows uint64 `json:"queue_overflows"`
}

// ReturnQueue reports the state and losses of a subscriber queue.
type ReturnQueue struct {
	Name      string `json:"name"`
	Policy    string `json:"policy"`
	Pending   int    `json:"pending"`
	Capacity  int    `json:"capacity"`
	Dropped   uint64 `json:"dropped"`
	Abandoned uint64 `json:"abandoned"`
	Stopped   bool   `json:"stopped"`
}

// ReturnDataPlane reports aggregate packet delivery and queue counters.
type ReturnDataPlane struct {
	Duplicates  uint64 `json:"duplicates"`
	Subscribers int    `json:"subscribers"`
	Dropped     uint64 `json:"dropped"`
	Abandoned   uint64 `json:"abandoned"`
	Overflows   uint64 `json:"overflows"`
}
