package handler

import (
	"strconv"
	"time"

	"github.com/APRSCN/aprsgo/internal/model"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/APRSCN/aprsgo/internal/system"
	"github.com/gofiber/fiber/v3"
)

const defaultStatsWindow = 24 * time.Hour

// Stats returns stats as JSON
func Stats(c fiber.Ctx) error {
	from, to := statsRange(c)
	stats := model.StatsReturn{
		Memory:         system.StatsMemory.ToSliceRange(from, to),
		UplinkPacketRX: uplink.StatsPacketRX.ToSliceRange(from, to),
		UplinkPacketTX: uplink.StatsPacketTX.ToSliceRange(from, to),
		UplinkBytesRX:  uplink.StatsBytesRX.ToSliceRange(from, to),
		UplinkBytesTX:  uplink.StatsBytesTX.ToSliceRange(from, to),
	}

	return model.RespSuccess(c, stats)
}

func statsRange(c fiber.Ctx) (float64, float64) {
	to := parseUnixQuery(c.Query("to"))
	if to <= 0 {
		to = float64(time.Now().UnixNano()) / 1e9
	}

	from := parseUnixQuery(c.Query("from"))
	if since := c.Query("since"); since != "" {
		if d, err := time.ParseDuration(since); err == nil {
			from = to - d.Seconds()
		} else if seconds, err := strconv.ParseFloat(since, 64); err == nil {
			from = to - seconds
		}
	}
	if from <= 0 {
		from = to - defaultStatsWindow.Seconds()
	}
	if from > to {
		from, to = to, from
	}
	return from, to
}

func parseUnixQuery(v string) float64 {
	if v == "" {
		return 0
	}
	f, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0
	}
	return f
}
