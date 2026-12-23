package handler

import (
	"runtime"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/handler/api"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/peer"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/APRSCN/aprsgo/internal/pkg/utils"
	"github.com/APRSCN/aprsgo/internal/system"
	"github.com/gofiber/fiber/v3"
)

// Status returns the dashboard snapshot as JSON. Hidden ports and private
// operator email addresses are excluded from the public response.
func Status(c fiber.Ctx) error {
	timeNow := time.Now()
	cfg, sysStatus := config.Get(), system.Snapshot()
	cpuModel := sysStatus.Model
	if cpuModel == "" {
		cpuModel = cfg.Server.Model
	}
	if cpuModel == "" {
		cpuModel = utils.DefaultProcessorName()
	}

	ups := uplinkViews(uplink.List(), cfg.Server.ID)
	// The legacy singular field is meaningful only for a single group.
	var up *api.ReturnUplink
	if len(ups) == 1 {
		up = ups[0]
	}
	// Dashboard totals represent uplink traffic: RX from the upstream server
	// and TX sent upstream. Client fan-out counters remain visible in the
	// listener/client tables, but are not mixed into these summary cards.
	bus := dataplane.Default.Stats()
	us := uplink.StatsSnapshot()
	totals := api.ReturnTotals{
		Clients:       listener.GlobalClientCount(),
		PacketRX:      us.ReceivedPackets,
		PacketTX:      us.SentPackets,
		BytesRX:       us.ReceivedBytes,
		BytesTX:       us.SentBytes,
		PacketRXRate:  us.RecvPacketRate,
		PacketTXRate:  us.SendPacketRate,
		BytesRXRate:   us.RecvByteRate,
		BytesTXRate:   us.SendByteRate,
		Dupes:         bus.Duplicates,
		PositionCache: historydb.Positions.Len(),
	}

	if !cfg.Server.ShowEmail {
		cfg.Admin.Email = ""
	}
	return api.RespSuccess(c, api.ReturnStatus{
		Caches: map[string]api.ReturnCache{
			"positions": cacheView(historydb.Positions.Stats()),
			"igates":    cacheView(dataplane.Default.IGateStats()),
			"dedup":     cacheView(dataplane.Default.DupeStats()),
		},
		DataPlane: api.ReturnDataPlane{Duplicates: bus.Duplicates, Subscribers: bus.Subscribers, Dropped: bus.Dropped, Abandoned: bus.Abandoned, Overflows: bus.Overflows},
		Uplinks:   ups,
		Server: api.ReturnServer{
			Admin:      cfg.Admin.Name,
			Email:      cfg.Admin.Email,
			OS:         utils.PrettierOSName(),
			Arch:       runtime.GOARCH,
			ID:         cfg.Server.ID,
			Software:   meta.ENName,
			Codename:   meta.Codename,
			Version:    meta.Version,
			Now:        timeNow,
			Uptime:     timeNow.Sub(meta.StartAt).Seconds(),
			Model:      cpuModel,
			Percent:    sysStatus.Percent,
			Memory:     sysStatus.Memory,
			Goroutines: runtime.NumGoroutine(),
		},
		Totals:    totals,
		Uplink:    up,
		Peers:     peerViews(peer.List()),
		Listeners: listenerViews(listener.ListenersSnapshot()),
	})
}

func cacheView(s historydb.CacheStats) api.ReturnCache {
	return api.ReturnCache{Entries: s.Entries, Capacity: s.Capacity, Evicted: s.Evicted, Expired: s.Expired, Rejected: s.Rejected}
}

func listenerViews(ports []listener.ListenerSnapshot) []*api.ReturnListener {
	listeners := make([]*api.ReturnListener, 0, len(ports))
	for _, l := range ports {
		if l.Visible == "hidden" {
			continue
		}
		st := l.Stats
		listeners = append(listeners, &api.ReturnListener{
			Name:         l.Name,
			Output:       outputView(st),
			Mode:         l.Type,
			Protocol:     l.Protocol,
			Host:         l.Host,
			Port:         l.Port,
			Filter:       l.Filter,
			OnlineClient: l.OnlineClient,
			PeakClient:   l.PeakClient,
			PacketRX:     st.ReceivedPackets,
			PacketRXRate: st.RecvPacketRate,
			PacketTX:     st.SentPackets,
			PacketTXRate: st.SendPacketRate,
			BytesRX:      st.ReceivedBytes,
			BytesRXRate:  st.RecvByteRate,
			BytesTX:      st.SentBytes,
			BytesTXRate:  st.SendByteRate,
		})
	}
	return listeners
}

func peerViews(links []peer.Info) []*api.ReturnPeer {
	peers := make([]*api.ReturnPeer, 0, len(links))
	for _, p := range links {
		peers = append(peers, &api.ReturnPeer{
			Name:  p.Name,
			ID:    p.ID,
			Addr:  p.Addr,
			Group: p.Group, Protocol: p.Protocol, State: p.State, Connections: p.Connections,
			DialAttempts: p.DialAttempts, LastRX: p.LastRX, LastTX: p.LastTX, LastError: p.LastError,
			Statistics: p.Stats, Queue: queueView(p.Queue),
		})
	}
	return peers
}
