package handler

import (
	"io/fs"
	"net"
	"runtime"
	runtimemetrics "runtime/metrics"
	"strconv"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/dataplane"
	"github.com/APRSCN/aprsgo/internal/infra/config"
	"github.com/APRSCN/aprsgo/internal/is2"
	"github.com/APRSCN/aprsgo/internal/meta"
	"github.com/APRSCN/aprsgo/internal/metrics"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/APRSCN/aprsgo/internal/network/peer"
	"github.com/APRSCN/aprsgo/internal/network/uplink"
	"github.com/APRSCN/aprsgo/internal/pkg/historydb"
	"github.com/gofiber/fiber/v3"
)

// Supervisors and monitoring agents consume the unwrapped status document.
// Keep its schema independent of the versioned dashboard API.
type monitorDocument struct {
	Server        monitorServer   `json:"server"`
	StatusOptions string          `json:"status_options,omitempty"`
	MOTD          string          `json:"motd,omitempty"`
	Totals        map[string]any  `json:"totals"`
	Errors        [2]string       `json:"rx_errs"`
	Dupecheck     duplicateCounts `json:"dupecheck"`
	History       historyStatus   `json:"historydb"`
	Memory        memoryStatus    `json:"memory"`
	HTTP          httpStatus      `json:"http"`
	Listeners     []monitorPort   `json:"listeners"`
	Clients       []monitorLink   `json:"clients"`
	Peers         []monitorLink   `json:"peers"`
	Uplinks       []monitorLink   `json:"uplinks"`
	Alarms        []monitorAlarm  `json:"alarms"`
}

type monitorServer struct {
	ID            string `json:"server_id"`
	Admin         string `json:"admin"`
	Email         string `json:"email"`
	Software      string `json:"software"`
	Version       string `json:"software_version"`
	Features      string `json:"software_build_features"`
	OS            string `json:"os"`
	Uptime        int64  `json:"uptime"`
	Now           int64  `json:"time_now"`
	Tick          int64  `json:"tick_now"`
	Started       int64  `json:"time_started"`
	Q             string `json:"q_protocol_id"`
	DisallowOther int    `json:"disallow_other_q_protocols"`
	IS2           bool   `json:"is2"`
}

type httpStatus struct {
	Clients     int64  `json:"clients"`
	Maximum     int64  `json:"clients_max"`
	Connections uint64 `json:"connections"`
	Rejected    uint64 `json:"connections_rejected"`
}

type duplicateCounts struct {
	Dropped uint64 `json:"dupes_dropped"`
	Unique  uint64 `json:"uniques_out"`
}

type memoryStatus struct {
	HeapBytes     uint64 `json:"go_heap_bytes"`
	HeapGoal      uint64 `json:"go_heap_goal_bytes"`
	Positions     int    `json:"historydb_cells_used"`
	PositionLimit int    `json:"historydb_cells_max"`
	Keys          int    `json:"dupecheck_cells_used"`
	KeyLimit      int    `json:"dupecheck_cells_max"`
	Rejected      uint64 `json:"dupecheck_rejected"`
	IGates        int    `json:"igates_used"`
	IGateLimit    int    `json:"igates_max"`
}

type historyStatus struct {
	Storetime int    `json:"storetime"`
	Capacity  int    `json:"capacity"`
	Cleaned   uint64 `json:"cleaned"`
	Evicted   uint64 `json:"evicted"`
}

type traffic struct {
	BytesRX    uint64    `json:"bytes_rx"`
	BytesTX    uint64    `json:"bytes_tx"`
	PacketsRX  uint64    `json:"pkts_rx"`
	PacketsTX  uint64    `json:"pkts_tx"`
	Ignored    uint64    `json:"pkts_ign"`
	Duplicates uint64    `json:"pkts_dup"`
	Errors     [2]uint64 `json:"rx_errs"`
}

type monitorPort struct {
	traffic
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Protocol string `json:"proto"`
	Address  string `json:"addr"`
	Filter   string `json:"filter,omitempty"`
	Clients  int    `json:"clients"`
	Peak     int    `json:"clients_peak"`
	Maximum  int    `json:"clients_max"`
	Connects uint64 `json:"connects"`
	IS2      bool   `json:"is2"`
	Upgrade  bool   `json:"is2_upgrade"`
}

type monitorLink struct {
	*is2.RTT
	*is2.FrameStats
	traffic
	Username  string `json:"username"`
	Software  string `json:"app_name"`
	Version   string `json:"app_version"`
	Verified  int    `json:"verified"`
	Local     string `json:"addr_loc"`
	Remote    string `json:"addr_rem"`
	Connected int64  `json:"t_connect"`
	Uptime    int64  `json:"since_connect"`
	Idle      int64  `json:"since_last_read"`
	Mode      string `json:"mode"`
	Protocol  string `json:"proto"`
	Link      string `json:"link,omitempty"`
	Queue     int    `json:"obuf_q"`
	Filter    string `json:"filter,omitempty"`
	UDP       int    `json:"udp_downstream,omitempty"`
}

func bit(v bool) int {
	if v {
		return 1
	}
	return 0
}

func elapsed(now, t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return max(0, int64(now.Sub(t)/time.Second))
}

func flow(st metrics.Statistics) traffic {
	return traffic{BytesRX: st.ReceivedBytes, BytesTX: st.SentBytes, PacketsRX: st.ReceivedPackets, PacketsTX: st.SentPackets, Ignored: st.ReceivedErrors + st.ReceivedQDrop, Duplicates: st.ReceivedDups,
		Errors: [2]uint64{st.ReceivedErrors, st.ReceivedQDrop}}
}

func streamProtocol(proto string) string {
	if proto == "tcp" {
		return ""
	}
	return proto
}

func portAddress(l listener.ListenerSnapshot) string {
	hosts := strings.Split(l.Host, ",")
	for i, h := range hosts {
		hosts[i] = net.JoinHostPort(strings.Trim(h, "[]"), strconv.Itoa(l.Port))
	}
	return strings.Join(hosts, ", ")
}

func monitoring(limit *httpLimit, web fs.FS) monitorDocument {
	now := time.Now()
	c := config.Get()
	s := &c.Server
	q := s.QProtocolID
	if q == "" {
		q = "A"
	}
	since := elapsed(now, meta.StartAt)
	features := "go tls"
	if runtime.GOOS == "linux" {
		features += " sctp"
	}
	if !c.NoIS2 {
		features += " is2"
	}
	doc := monitorDocument{
		Server: monitorServer{ID: s.ID, Admin: c.Admin.Name, Software: meta.ENName, Version: meta.Version, Features: features, IS2: !c.NoIS2, OS: runtime.GOOS + " " + runtime.GOARCH,
			Uptime: since, Now: now.Unix(), Tick: since, Started: meta.StartAt.Unix(), Q: q, DisallowOther: bit(s.DisallowOtherQProtocols)},
		HTTP:      httpStatus{Clients: limit.current.Load(), Maximum: limit.maximum.Load(), Connections: limit.total.Load(), Rejected: limit.rejected.Load()},
		Listeners: []monitorPort{}, Uplinks: []monitorLink{}, Peers: []monitorLink{},
	}
	if s.ShowEmail {
		doc.StatusOptions = "ShowEmail"
		doc.Server.Email = c.Admin.Email
	}
	if web != nil {
		if st, err := fs.Stat(web, "motd.html"); err == nil && st.Mode().IsRegular() {
			doc.MOTD = "/motd.html"
		}
	}
	pc := historydb.Positions.Stats()
	bus := dataplane.Default.Stats()
	doc.Dupecheck = duplicateCounts{Dropped: bus.Duplicates, Unique: bus.Uniques}
	doc.History = historyStatus{Storetime: int(pc.Retention / time.Second), Capacity: pc.Capacity, Cleaned: pc.Expired, Evicted: pc.Evicted}
	samples := []runtimemetrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}, {Name: "/gc/heap/goal:bytes"}}
	runtimemetrics.Read(samples)
	dupes, igates := dataplane.Default.DupeStats(), dataplane.Default.IGateStats()
	doc.Memory = memoryStatus{
		HeapBytes: samples[0].Value.Uint64(), HeapGoal: samples[1].Value.Uint64(),
		Positions: pc.Entries, PositionLimit: pc.Capacity,
		Keys: dupes.Entries, KeyLimit: dupes.Capacity, Rejected: dupes.Rejected,
		IGates: igates.Entries, IGateLimit: igates.Capacity,
	}

	ports, ups, peers := listener.ListenersSnapshot(), uplink.List(), peer.List()
	doc.Alarms = upstreamAlarms(now, s.Uplinks, ups)
	doc.Errors = [2]string{"unknown", "q_drop"}
	doc.Totals = statusTotals(monitorTotals(ports, ups, peers), s.MaxClients)
	for id, l := range ports {
		if l.Visible == "hidden" {
			continue
		}
		doc.Listeners = append(doc.Listeners, monitorPort{traffic: flow(l.Stats), ID: id + 1, Name: l.Name, Protocol: l.Protocol,
			Address: portAddress(l), Clients: l.OnlineClient, Peak: l.PeakClient, Maximum: l.MaxClients, Connects: l.Connects, Filter: l.Filter, IS2: l.IS2, Upgrade: l.Upgrade})
	}
	clients := listener.LiveClients()
	doc.Clients = make([]monitorLink, 0, len(clients))
	for _, cl := range clients {
		if cl.Hidden {
			continue
		}
		doc.Clients = append(doc.Clients, monitorLink{traffic: flow(cl.Stats), Username: cl.ID, Verified: cl.Verification, RTT: cl.RTT, Software: cl.Software,
			Version: cl.Version, Remote: cl.Addr, Local: cl.At, Connected: cl.Uptime.Unix(), Uptime: elapsed(now, cl.Uptime), Idle: elapsed(now, cl.Last),
			Protocol: streamProtocol(cl.Protocol), Mode: cl.Mode, Link: cl.Link, Queue: cl.OutQ, Filter: cl.Filter, UDP: bit(cl.UDPPort != 0)})
	}
	for _, u := range ups {
		if !u.Up {
			continue
		}
		verified := 1
		if u.Secure {
			verified = 3
		}
		name, version, _ := strings.Cut(u.Server, " ")
		doc.Uplinks = append(doc.Uplinks, monitorLink{traffic: flow(u.Stats), Username: u.ServerID, Link: u.Link, RTT: u.RTT, Verified: verified, Software: name, Version: version, Remote: u.RemoteAddr, Local: u.LocalAddr,
			Connected: u.Since.Unix(), Uptime: elapsed(now, u.Since), Idle: elapsed(now, u.LastRX), Protocol: u.Protocol, Mode: u.Mode, Queue: u.Queue.Pending})
	}
	for _, p := range peers {
		doc.Peers = append(doc.Peers, monitorLink{traffic: flow(p.Stats), Username: p.ID, Software: p.Software, Link: p.Link, Verified: p.Verified, RTT: p.RTT, FrameStats: p.Frames, Remote: p.Addr, Idle: elapsed(now, p.LastRX), Protocol: p.Protocol, Mode: "corepeer", Queue: p.Queue.Pending})
	}
	return doc
}

// The status document mixes scalar counters with per-transport
// arrays indexed by rx_errs. Keep counter histories strictly numeric
func statusTotals(counters map[string]uint64, maxClients int) map[string]any {
	result := make(map[string]any, len(counters)+4)
	for k, v := range counters {
		result[k] = v
	}
	result["clients_max"] = maxClients
	for _, proto := range []string{"tcp", "udp", "sctp"} {
		q := counters[proto+"_q_drop"]
		result[proto+"_rx_errs"] = [2]uint64{counters[proto+"_pkts_ign"] - q, q}
	}
	return result
}

func monitorTotals(ports []listener.ListenerSnapshot, ups []uplink.Info, peers []peer.Info) map[string]uint64 {
	t := map[string]uint64{"clients": uint64(listener.GlobalClientCount()), "connects": 0}
	add := func(proto string, st metrics.Statistics) {
		t[proto+"_bytes_rx"] += st.ReceivedBytes
		t[proto+"_bytes_tx"] += st.SentBytes
		t[proto+"_pkts_rx"] += st.ReceivedPackets
		t[proto+"_pkts_tx"] += st.SentPackets
		t[proto+"_pkts_ign"] += st.ReceivedErrors + st.ReceivedQDrop
		t[proto+"_q_drop"] += st.ReceivedQDrop
		t[proto+"_pkts_dup"] += st.ReceivedDups
		t[proto+"_bytes_rx_rate"] += uint64(st.RecvByteRate)
		t[proto+"_bytes_tx_rate"] += uint64(st.SendByteRate)
	}
	for _, proto := range []string{"tcp", "udp", "sctp"} {
		add(proto, metrics.Statistics{})
	}
	for _, p := range ports {
		add(p.Protocol, p.Stats)
		t["connects"] += p.Connects
	}
	for _, u := range ups {
		if u.Protocol != "" {
			add(u.Protocol, u.Stats)
		}
	}
	for _, p := range peers {
		add(p.Protocol, p.Stats)
	}
	for _, key := range []string{"bytes_rx", "bytes_tx", "pkts_rx", "pkts_tx", "bytes_rx_rate", "bytes_tx_rate"} {
		t[key] = t["tcp_"+key] + t["udp_"+key] + t["sctp_"+key]
	}
	dataplane.Default.Receipts.Counters(t)
	return t
}

func registerMonitoring(app *fiber.App, limit *httpLimit, web fs.FS) {
	encode := app.Config().JSONEncoder
	render := func() ([]byte, error) { return encode(monitoring(limit, web)) }
	app.Get("/status.json", func(c fiber.Ctx) error {
		body, err := limit.statusReport(render).result()
		if err != nil {
			return err
		}
		c.Set(fiber.HeaderContentType, fiber.MIMEApplicationJSONCharsetUTF8)
		return c.Send(body)
	})
	app.Get("/counterdata", limit.history.serve)
	app.Get("/strings", func(c fiber.Ctx) error {
		title, ok := map[string]string{"en": "APRSGo server status", "zh": "APRSGo 服务器状态"}[c.Query("lang")]
		if !ok {
			return c.SendStatus(fiber.StatusNotFound)
		}
		return c.JSON(struct {
			Title string `json:"APRSC_STATUS_TITLE"`
		}{title})
	})
	app.Get("/healthz", func(c fiber.Ctx) error { return c.SendString("ok\n") })
	app.Get("/readyz", ready)
}
