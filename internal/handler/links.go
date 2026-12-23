package handler

import (
	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/handler/api"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/APRSCN/aprsutils/client"
)

func outputView(s metrics.Statistics) api.ReturnOutput {
	return api.ReturnOutput{SendErrors: s.SendErrors, DroppedPackets: s.DroppedPackets, QueueOverflows: s.QueueOverflows}
}

func queueView(q dataplane.QueueStats) api.ReturnQueue {
	return api.ReturnQueue{Name: q.Name, Policy: q.Policy, Pending: q.Pending, Capacity: q.Capacity,
		Dropped: q.Dropped, Abandoned: q.Abandoned, Stopped: q.Stopped}
}

func uplinkViews(links []uplink.Info, id string) []*api.ReturnUplink {
	out := make([]*api.ReturnUplink, 0, len(links))
	for _, link := range links {
		s := link.Stats
		mode := client.Mode(link.Mode)
		if mode == "full" {
			mode = client.Fullfeed
		}
		out = append(out, &api.ReturnUplink{
			ID: id, Group: link.Group, State: link.State, LastError: link.LastError,
			Mode: mode, Protocol: client.Protocol(link.Protocol), Host: link.Host, Port: link.Port,
			ServerID: link.ServerID, Server: link.Server, RealAddr: link.RemoteAddr,
			Up: link.Up, Uptime: link.Since, Last: link.LastRX,
			PacketRX: s.ReceivedPackets, PacketRXDup: s.ReceivedDups, PacketRXErr: s.ReceivedErrors, PacketRXRate: s.RecvPacketRate,
			PacketTX: s.SentPackets, PacketTXRate: s.SendPacketRate, BytesRX: s.ReceivedBytes, BytesRXRate: s.RecvByteRate,
			BytesTX: s.SentBytes, BytesTXRate: s.SendByteRate, Output: outputView(s), Queue: queueView(link.Queue),
		})
	}
	return out
}
