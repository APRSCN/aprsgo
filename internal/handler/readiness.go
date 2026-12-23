package handler

import (
	"time"

	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/gofiber/fiber/v3"
)

type monitorAlarm struct {
	Err   string `json:"err"`
	Set   int    `json:"set"`
	Start int64  `json:"start"`
	End   int64  `json:"end"`
}

// A read-only feed keeps an intentional receive-only server useful. It cannot
// take the place of a writable route when local clients depend on one.
func upstreamReady(settings []config.UplinkConfig, live []uplink.Info) bool {
	if len(settings) == 0 {
		return true
	}
	writable := false
	for _, u := range settings {
		writable = writable || u.Writable()
	}
	for _, u := range live {
		if !u.Up || u.State != "up" {
			continue
		}
		if !writable || (config.UplinkConfig{Mode: u.Mode}).Writable() {
			return true
		}
	}
	return false
}

func upstreamAlarms(now time.Time, settings []config.UplinkConfig, live []uplink.Info) []monitorAlarm {
	if upstreamReady(settings, live) {
		return []monitorAlarm{}
	}
	since := now
	for _, u := range live {
		if !u.UnavailableSince.IsZero() && u.UnavailableSince.Before(since) {
			since = u.UnavailableSince
		}
	}
	return []monitorAlarm{{Err: "no_uplink", Set: 1, Start: since.Unix(), End: now.Add(time.Hour).Unix()}}
}

func clientCapacity(maximum, online int, regional bool, ports []listener.ListenerSnapshot) bool {
	if maximum > 0 && online >= maximum {
		return false
	}
	hasPublic := false
	for _, p := range ports {
		if regional && !p.RegionalFilter {
			continue
		}
		if p.Protocol != "tcp" || p.Port != 14580 || p.Type != "client" || p.IS2 {
			continue
		}
		hasPublic = true
		if p.MaxClients == 0 || p.OnlineClient < p.MaxClients {
			return true
		}
	}
	return !regional && !hasPublic
}

func ready(c fiber.Ctx) error {
	cfg := config.Get()
	if !upstreamReady(cfg.Server.Uplinks, uplink.List()) {
		return c.Status(fiber.StatusServiceUnavailable).SendString("upstream unavailable\n")
	}
	if !clientCapacity(cfg.Server.MaxClients, listener.GlobalClientCount(), cfg.Tier2, listener.ListenersSnapshot()) {
		return c.Status(fiber.StatusServiceUnavailable).SendString("client capacity reached\n")
	}
	return c.SendString("ready\n")
}
