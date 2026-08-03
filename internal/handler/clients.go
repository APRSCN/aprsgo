package handler

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/APRSCN/aprsgo/internal/model"
	"github.com/APRSCN/aprsgo/internal/network/listener"
	"github.com/gofiber/fiber/v3"
)

const (
	defaultClientsPageSize = 20
	maxClientsPageSize     = 500
	defaultClientsSort     = "uptime"
)

// Clients returns one page of the connected-client list as JSON.
//
// Query parameters:
//   - page:      1-based page number (default 1, clamped to the last page)
//   - page_size: rows per page (default 20, max 500)
//   - sort:      sort key (default "uptime"; unknown keys fall back to it)
//   - order:     "asc" (default) or "desc"
//
// The default order (uptime ascending, i.e. longest-connected first) is stable
// across refreshes: rows keep their position and new connections append at the
// end, instead of jumping around with Go's random map iteration order.
func Clients(c fiber.Ctx) error {
	sortKey := c.Query("sort", defaultClientsSort)
	if !validClientSortKey(sortKey) {
		sortKey = defaultClientsSort
	}
	desc := strings.EqualFold(c.Query("order"), "desc")

	clients := make([]*model.ReturnClient, 0)
	for _, v := range listener.ClientsSnapshot() {
		clients = append(clients, &model.ReturnClient{
			At:           v.At,
			Port:         v.Port,
			ID:           v.ID,
			Verified:     v.Verified,
			Addr:         v.Addr,
			Uptime:       v.Uptime,
			Last:         v.Last,
			LastTX:       v.LastTX,
			Software:     v.Software,
			Version:      v.Version,
			Filter:       v.Filter,
			OutQ:         v.OutQ,
			MsgRcpts:     v.MsgRcpts,
			PacketRX:     v.Stats.ReceivedPackets,
			PacketRXDup:  v.Stats.ReceivedDups,
			PacketRXErr:  v.Stats.ReceivedErrors,
			PacketRXRate: v.Stats.RecvPacketRate,
			PacketTX:     v.Stats.SentPackets,
			PacketTXRate: v.Stats.SendPacketRate,
			BytesRX:      v.Stats.ReceivedBytes,
			BytesRXRate:  v.Stats.RecvByteRate,
			BytesTX:      v.Stats.SentBytes,
			BytesTXRate:  v.Stats.SendByteRate,
		})
	}

	sortClients(clients, sortKey, desc)

	page := queryInt(c, "page", 1)
	pageSize := queryInt(c, "page_size", defaultClientsPageSize)
	start, end, page, pageSize := clientsPage(len(clients), page, pageSize)

	return model.RespSuccess(c, model.ReturnClientList{
		Total:    len(clients),
		Page:     page,
		PageSize: pageSize,
		Clients:  clients[start:end],
	})
}

// queryInt parses an integer query parameter, returning def when absent or
// malformed.
func queryInt(c fiber.Ctx, key string, def int) int {
	v := c.Query(key)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// clientsPage clamps the requested page/pageSize and returns the slice bounds
// [start, end) for that page along with the effective values. The page is
// clamped into the valid range so a shrinking client list never yields an
// empty page while earlier pages still have rows.
func clientsPage(total, page, pageSize int) (start, end, effPage, effSize int) {
	if pageSize < 1 {
		pageSize = defaultClientsPageSize
	}
	if pageSize > maxClientsPageSize {
		pageSize = maxClientsPageSize
	}

	lastPage := (total + pageSize - 1) / pageSize
	if lastPage < 1 {
		lastPage = 1
	}
	if page < 1 {
		page = 1
	}
	if page > lastPage {
		page = lastPage
	}

	start = (page - 1) * pageSize
	if start > total {
		start = total
	}
	end = start + pageSize
	if end > total {
		end = total
	}
	return start, end, page, pageSize
}

// validClientSortKey reports whether key is a supported client sort key.
func validClientSortKey(key string) bool {
	switch key {
	case "id", "port", "verified", "addr", "uptime", "last", "last_tx",
		"software", "filter", "packet_rx", "packet_tx", "bytes_rx", "bytes_tx",
		"out_q", "msg_rcpts":
		return true
	}
	return false
}

// sortClients sorts the list by the given key. Ties always fall through to
// (ID, Addr, Port) ascending so the resulting order is fully deterministic —
// equal-valued rows cannot swap places between refreshes.
func sortClients(clients []*model.ReturnClient, key string, desc bool) {
	slices.SortFunc(clients, func(a, b *model.ReturnClient) int {
		c := compareClients(a, b, key)
		if desc {
			c = -c
		}
		if c != 0 {
			return c
		}
		if c = cmpFold(a.ID, b.ID); c != 0 {
			return c
		}
		if c = cmpFold(a.Addr, b.Addr); c != 0 {
			return c
		}
		return cmp.Compare(a.Port, b.Port)
	})
}

// compareClients compares a single sort key of two clients.
func compareClients(a, b *model.ReturnClient, key string) int {
	switch key {
	case "id":
		return cmpFold(a.ID, b.ID)
	case "port":
		return cmp.Compare(a.Port, b.Port)
	case "verified":
		return cmpBool(a.Verified, b.Verified)
	case "addr":
		return cmpFold(a.Addr, b.Addr)
	case "uptime":
		return cmpTime(a.Uptime, b.Uptime)
	case "last":
		return cmpTime(a.Last, b.Last)
	case "last_tx":
		return cmpTime(a.LastTX, b.LastTX)
	case "software":
		return cmpFold(a.Software, b.Software)
	case "filter":
		return cmpFold(a.Filter, b.Filter)
	case "packet_rx":
		return cmp.Compare(a.PacketRX, b.PacketRX)
	case "packet_tx":
		return cmp.Compare(a.PacketTX, b.PacketTX)
	case "bytes_rx":
		return cmp.Compare(a.BytesRX, b.BytesRX)
	case "bytes_tx":
		return cmp.Compare(a.BytesTX, b.BytesTX)
	case "out_q":
		return cmp.Compare(a.OutQ, b.OutQ)
	case "msg_rcpts":
		return cmp.Compare(a.MsgRcpts, b.MsgRcpts)
	}
	return 0
}

// cmpFold compares two strings case-insensitively, falling back to the exact
// comparison so distinct strings never compare equal.
func cmpFold(a, b string) int {
	if c := cmp.Compare(strings.ToLower(a), strings.ToLower(b)); c != 0 {
		return c
	}
	return cmp.Compare(a, b)
}

// cmpBool orders false before true.
func cmpBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case b:
		return -1
	default:
		return 1
	}
}

// cmpTime orders earlier times first (zero times sort first).
func cmpTime(a, b time.Time) int {
	switch {
	case a.Equal(b):
		return 0
	case a.Before(b):
		return -1
	default:
		return 1
	}
}
