package metrics

// Statistics holds all statistics data
type Statistics struct {
	SendErrors      uint64 `json:"send_errors"`
	DroppedPackets  uint64 `json:"dropped_packets"`
	QueueOverflows  uint64 `json:"queue_overflows"`
	SentPackets     uint64 `json:"sent_packets"`
	ReceivedPackets uint64 `json:"received_packets"`
	ReceivedDups    uint64 `json:"received_dups"`
	ReceivedErrors  uint64 `json:"received_errors"`
	ReceivedQDrop   uint64 `json:"received_q_drop"`
	SentBytes       uint64 `json:"sent_bytes"`
	ReceivedBytes   uint64 `json:"received_bytes"`

	// Rates (packets or bytes per second, averaged over RateWindow)
	SendPacketRate float64 `json:"send_packet_rate"`
	RecvPacketRate float64 `json:"recv_packet_rate"`
	SendByteRate   float64 `json:"send_byte_rate"`
	RecvByteRate   float64 `json:"recv_byte_rate"`
}
