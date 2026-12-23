package is2

import (
	"math"
	"strconv"
	"strings"

	pb "github.com/APRSCN/aprsgo/internal/is2/aprsis2"
)

// Metadata accepts the radio fields of an #is2-meta comment. Each value is
// independent. Unknown or invalid values do not invalidate the other fields.
func Metadata(line string) *pb.ISPacket {
	p := new(pb.ISPacket)
	for _, word := range strings.Fields(line) {
		key, value, ok := strings.Cut(word, "=")
		if !ok {
			continue
		}
		switch key {
		case "rx_rssi_dbm", "rx_snr_db":
			f, err := strconv.ParseFloat(value, 32)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				continue
			}
			if key == "rx_rssi_dbm" {
				p.OptionalRxRssiDbm = &pb.ISPacket_RxRssiDbm{RxRssiDbm: float32(f)}
			} else {
				p.OptionalRxSnrDb = &pb.ISPacket_RxSnrDb{RxSnrDb: float32(f)}
			}
		case "rx_frequency":
			f, err := strconv.ParseFloat(value, 64)
			if err == nil && f > 0 && !math.IsInf(f, 0) {
				p.OptionalRxFrequency = &pb.ISPacket_RxFrequency{RxFrequency: f}
			}
		case "rx_modem", "rx_bitrate":
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil || n == 0 {
				continue
			}
			if key == "rx_bitrate" {
				p.OptionalRxBitrate = &pb.ISPacket_RxBitrate{RxBitrate: uint32(n)}
			} else if n <= 1024 {
				p.RxModem = pb.ISPacket_ModemType(n)
			}
		}
	}
	return p
}

func copyRadio(out, in *pb.ISPacket) {
	if in == nil {
		return
	}
	if v := float64(in.GetRxRssiDbm()); !math.IsNaN(v) && !math.IsInf(v, 0) {
		out.OptionalRxRssiDbm = in.OptionalRxRssiDbm
	}
	if v := float64(in.GetRxSnrDb()); !math.IsNaN(v) && !math.IsInf(v, 0) {
		out.OptionalRxSnrDb = in.OptionalRxSnrDb
	}
	if in.GetRxBitrate() > 0 {
		out.OptionalRxBitrate = in.OptionalRxBitrate
	}
	if v := in.GetRxFrequency(); v > 0 && !math.IsInf(v, 0) {
		out.OptionalRxFrequency = in.OptionalRxFrequency
	}
	if in.RxModem > 0 && in.RxModem <= 1024 {
		out.RxModem = in.RxModem
	}
}
