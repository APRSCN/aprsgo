package api

// StatsReturn holds [unix seconds, value] samples; nil values represent gaps.
type StatsReturn struct {
	Memory         [][2]any `json:"memory"`
	UplinkPacketRX [][2]any `json:"uplink_packet_rx"`
	UplinkPacketTX [][2]any `json:"uplink_packet_tx"`
	UplinkBytesRX  [][2]any `json:"uplink_bytes_rx"`
	UplinkBytesTX  [][2]any `json:"uplink_bytes_tx"`
}
