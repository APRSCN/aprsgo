package config

import "fmt"

// StaticConfig is a validated process configuration. DirectiveMode identifies
// line-oriented input. Tier2 and NoIS2 come from startup options.
type StaticConfig struct {
	DirectiveMode bool `mapstructure:"-"`
	Tier2         bool `mapstructure:"-"`
	NoIS2         bool `mapstructure:"-"`
	Server        struct {
		// Buffer budget in KiB. Input is clamped to the protocol limit
		BuffSize int `mapstructure:"buff_size"`
		// Fallback CPU name when hardware probing fails; empty uses architecture.
		Model             string         `mapstructure:"model"`
		ID                string         `mapstructure:"id"`
		Passcode          string         `mapstructure:"passcode"`
		RunDir            string         `mapstructure:"run_dir"`
		FileLimit         int            `mapstructure:"file_limit"`
		WorkerThreads     int            `mapstructure:"worker_threads"`
		StatsInterval     int            `mapstructure:"stats_interval"`
		ExpiryInterval    int            `mapstructure:"expiry_interval"`
		LastPositionCache int            `mapstructure:"last_position_cache"`
		PeerKeys          map[int]string `mapstructure:"peer_keys"`
		PeerKeyTransmit   int            `mapstructure:"peer_key_transmit"`
		NoReceived        bool           `mapstructure:"no_received"`
		NoReceivedAddr    bool           `mapstructure:"no_received_addr"`
		ReceivedAgeDrop   bool           `mapstructure:"received_age_drop"`
		LoginBanner       string         `mapstructure:"login_banner"`
		QuirksMode        bool           `mapstructure:"quirks_mode"`
		DisallowIGateCall []string       `mapstructure:"disallow_igate_call"`

		// Global maximum number of simultaneous clients across all listeners.
		// 0 means unlimited.
		MaxClients int `mapstructure:"max_clients"`
		// Idle disconnect timeout for connected clients, in seconds.
		// 0 keeps the built-in default.
		ClientTimeout int `mapstructure:"client_timeout"`
		// Time a connection may stay open without logging in, in seconds.
		// 0 keeps the built-in default.
		LoginTimeout int `mapstructure:"login_timeout"`
		// Idle disconnect timeout for the upstream uplink, in seconds.
		// 0 keeps the built-in default.
		UpstreamTimeout int `mapstructure:"upstream_timeout"`

		// DisallowUnverified rejects transit TCPXX/qAX and suppresses the error
		// reply to local unverified uploads. Local unverified input never relays;
		// its own position may update only that session's m/ center.
		DisallowUnverified bool `mapstructure:"disallow_unverified"`
		// DisallowLoginCall rejects logins whose callsign matches any of these
		// glob patterns (case-insensitive).
		DisallowLoginCall []string `mapstructure:"disallow_login_call"`
		// DisallowSourceCall drops packets whose source callsign matches any of
		// these glob patterns (case-insensitive), in addition to the built-in
		// list of bogus callsigns.
		DisallowSourceCall []string `mapstructure:"disallow_source_call"`
		// DisallowOtherQProtocols drops packets whose q-construct protocol id
		// differs from QProtocolID.
		DisallowOtherQProtocols bool `mapstructure:"disallow_other_q_protocols"`
		// QProtocolID is the accepted q-construct protocol id letter (default
		// "A").
		QProtocolID string `mapstructure:"q_protocol_id"`

		// UplinkBindV4 / UplinkBindV6 optionally bind the local source address
		// for outbound uplink connections, chosen by the remote address family.
		// Empty lets the OS choose.
		UplinkBindV4 string `mapstructure:"uplink_bind_v4"`
		UplinkBindV6 string `mapstructure:"uplink_bind_v6"`

		// Status is the original combined endpoint. Explicit HTTP endpoints
		// separate monitoring from uploads and may bind multiple addresses.
		Status         Endpoint   `mapstructure:"status"`
		HTTPStatus     []Endpoint `mapstructure:"http_status"`
		HTTPUpload     []Endpoint `mapstructure:"http_upload"`
		HTTPMaxClients int        `mapstructure:"http_max_clients"`
		ShowEmail      bool       `mapstructure:"show_email"`
		// Mode: fullfeed [Everything] / client [Client-defined filters;
		// "igate" and "userfilter" are aliases] / clientonly [Client-only Q
		// policy with user filters] / dupefeed [Only duplicates,
		// receive-only] / udpsubmit [UDP uploads only]
		Listeners []ListenerConfig `mapstructure:"listeners"`
		Uplinks   []UplinkConfig   `mapstructure:"uplinks"`
		// Core peers: UDP/TCP links exchanging raw APRS lines.
		// 'peer' is kept for backwards compatibility (a single group); use
		// 'peergroups' for multiple independent mesh groups.
		Peer       PeerGroupConfig   `mapstructure:"peer"`
		PeerGroups []PeerGroupConfig `mapstructure:"peergroups"`
	} `mapstructure:"server"`
	Admin struct {
		Name  string `mapstructure:"name"`
		Email string `mapstructure:"email"`
	} `mapstructure:"admin"`
	Log struct {
		Name       string `mapstructure:"name"`
		File       string `mapstructure:"file"`
		Level      string `mapstructure:"level"`
		Output     string `mapstructure:"output"`
		MaxSize    int    `mapstructure:"max_size"`
		MaxBackups int    `mapstructure:"max_backups"`
		MaxAge     int    `mapstructure:"max_age"`
		Compress   bool   `mapstructure:"compress"`
	} `mapstructure:"log"`
}

// HTTPClientLimit returns the combined connection budget of the status
// and upload endpoints, including the default derived from FileLimit.
func (c StaticConfig) HTTPClientLimit() int {
	n := c.Server.HTTPMaxClients
	if n == 0 {
		n = 256
		if c.Server.FileLimit > 0 {
			files := c.Server.FileLimit
			n = max(1, min(100, files/10), files-c.Server.MaxClients-200)
		}
	}
	return n
}

// Endpoint pairs an address or hostname with a transport port.
type Endpoint struct {
	Host string `mapstructure:"host" json:"host"`
	Port int    `mapstructure:"port" json:"port"`
}

// UplinkConfig selects an upstream feed. Members of one group are alternatives.
// In multiro mode each entry receives a separate, read-only feed.
type UplinkConfig struct {
	Name       string `mapstructure:"name" json:"name"`
	Mode       string `mapstructure:"mode" json:"mode"`
	Protocol   string `mapstructure:"protocol" json:"protocol"`
	Host       string `mapstructure:"host" json:"host"`
	Port       int    `mapstructure:"port" json:"port"`
	Group      string `mapstructure:"group" json:"group"`
	TLS        bool   `mapstructure:"tls" json:"tls"`
	Cert       string `mapstructure:"cert" json:"cert"`
	Key        string `mapstructure:"key" json:"key"`
	CA         string `mapstructure:"ca" json:"ca"`
	CRL        string `mapstructure:"crl" json:"crl"`
	ServerName string `mapstructure:"server_name" json:"server_name"`
	IS2        bool   `mapstructure:"is2" json:"is2"`
}

// ListenerConfig describes a single inbound listener.
type ListenerConfig struct {
	Name     string `mapstructure:"name" json:"name"`
	Mode     string `mapstructure:"mode" json:"mode"`
	Protocol string `mapstructure:"protocol" json:"protocol"`
	Host     string `mapstructure:"host" json:"host"`
	Port     int    `mapstructure:"port" json:"port"`
	Visible  string `mapstructure:"visible" json:"visible"`
	Filter   string `mapstructure:"filter" json:"filter"`
	// TLS: when enabled, a tcp listener serves TLS (APRS-IS over TLS).
	// Requires Cert and Key (PEM file paths).
	TLS  bool   `mapstructure:"tls" json:"tls"`
	Cert string `mapstructure:"cert" json:"cert"`
	Key  string `mapstructure:"key" json:"key"`
	// ClientCA is an optional PEM file of CA certificates used to verify
	// client certificates. When set, a client presenting a certificate issued
	// by this CA whose callsign matches its login is accepted as verified
	// without a passcode.
	ClientCA          string `mapstructure:"client_ca" json:"client_ca"`
	RequireClientCert bool   `mapstructure:"require_client_cert" json:"require_client_cert"`
	CRL               string `mapstructure:"crl" json:"crl"`
	IS2               bool   `mapstructure:"is2" json:"is2"`
	NoIS2Upgrade      bool   `mapstructure:"no_is2_upgrade" json:"no_is2_upgrade"`

	// MaxClients caps the simultaneous clients on this listener (0 =
	// unlimited / use the global cap only).
	MaxClients int `mapstructure:"max_clients" json:"max_clients"`
	// Buffer budgets in KiB (0 = global buff_size). The reader is bounded by
	// wire limits. Output bounds both queued bytes and the number of frames
	IBufSize int `mapstructure:"ibuf_size" json:"ibuf_size"`
	OBufSize int `mapstructure:"obuf_size" json:"obuf_size"`
	// ACL is an ordered list of access-control rules, each "allow <CIDR>" or
	// "deny <CIDR>". When non-empty the default policy is denied.
	ACL []string `mapstructure:"acl" json:"acl"`
}

// PeerGroupConfig owns a local endpoint and its UDP/TCP remote peers.
type PeerGroupConfig struct {
	Name string `mapstructure:"name" json:"name"`
	// Shared local bind address for the configured peer transports.
	Host string `mapstructure:"host" json:"host"`
	Port int    `mapstructure:"port" json:"port"`
	// Remote peers to exchange traffic with.
	Peers []PeerConfig `mapstructure:"peers" json:"peers"`
}

// PeerConfig is a single remote peer within a group.
type PeerConfig struct {
	Name string `mapstructure:"name" json:"name"`
	ID   string `mapstructure:"id" json:"id"`
	Host string `mapstructure:"host" json:"host"`
	Port int    `mapstructure:"port" json:"port"`
	// Protocol selects this peer's transport: "udp" (default) or "tcp". Peers
	// within a group may mix transports.
	Protocol string `mapstructure:"protocol" json:"protocol"`
}

// KeyWarning reports a missing signing key without revealing key material.
func (c StaticConfig) KeyWarning() string {
	s := &c.Server
	if (len(s.PeerKeys) > 0 || s.PeerKeyTransmit != 0) && s.PeerKeys[s.PeerKeyTransmit] == "" {
		return fmt.Sprintf("PeerGroupKeyTransmit %d has no PeerGroupKey; IS2 UDP peering disabled", s.PeerKeyTransmit)
	}
	return ""
}
