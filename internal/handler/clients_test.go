package handler

import (
	"testing"
	"time"

	"github.com/APRSCN/aprsgo/internal/model"
)

func testClientList() []*model.ReturnClient {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return []*model.ReturnClient{
		{ID: "BG2ABC-1", Addr: "192.0.2.10:1000", Port: 14580, Uptime: base.Add(2 * time.Hour), BytesTX: 300},
		{ID: "bh1def", Addr: "192.0.2.11:1001", Port: 14580, Uptime: base.Add(1 * time.Hour), BytesTX: 100},
		{ID: "BA3XYZ", Addr: "192.0.2.12:1002", Port: 10152, Uptime: base, BytesTX: 200},
		// Same ID as the first entry (reconnect from another address).
		{ID: "BG2ABC-1", Addr: "192.0.2.9:999", Port: 14580, Uptime: base.Add(3 * time.Hour), BytesTX: 300},
	}
}

func ids(clients []*model.ReturnClient) []string {
	out := make([]string, 0, len(clients))
	for _, c := range clients {
		out = append(out, c.ID+"@"+c.Addr)
	}
	return out
}

func TestSortClientsDefaultUptime(t *testing.T) {
	clients := testClientList()
	sortClients(clients, "uptime", false)

	want := []string{
		"BA3XYZ@192.0.2.12:1002",
		"bh1def@192.0.2.11:1001",
		"BG2ABC-1@192.0.2.10:1000",
		"BG2ABC-1@192.0.2.9:999",
	}
	for i, w := range want {
		if got := ids(clients)[i]; got != w {
			t.Fatalf("uptime asc[%d] = %s, want %s", i, got, w)
		}
	}
}

func TestSortClientsCaseInsensitiveID(t *testing.T) {
	clients := testClientList()
	sortClients(clients, "id", false)

	// Case-folded: BA3XYZ < BG2ABC-1 < bh1def.
	want := []string{
		"BA3XYZ@192.0.2.12:1002",
		"BG2ABC-1@192.0.2.10:1000",
		"BG2ABC-1@192.0.2.9:999",
		"bh1def@192.0.2.11:1001",
	}
	for i, w := range want {
		if got := ids(clients)[i]; got != w {
			t.Fatalf("id asc[%d] = %s, want %s", i, got, w)
		}
	}
}

func TestSortClientsDescKeepsDeterministicTies(t *testing.T) {
	clients := testClientList()
	sortClients(clients, "bytes_tx", true)

	// 300, 300, 200, 100 — the two 300s tie and must stay ordered by (ID,
	// Addr) ascending regardless of the descending primary key.
	want := []string{
		"BG2ABC-1@192.0.2.10:1000",
		"BG2ABC-1@192.0.2.9:999",
		"BA3XYZ@192.0.2.12:1002",
		"bh1def@192.0.2.11:1001",
	}
	for i, w := range want {
		if got := ids(clients)[i]; got != w {
			t.Fatalf("bytes_tx desc[%d] = %s, want %s", i, got, w)
		}
	}
}

func TestSortClientsIsDeterministicAcrossShuffles(t *testing.T) {
	// Simulate map-iteration randomness by rotating the input; every rotation
	// must sort to the identical order.
	ref := testClientList()
	sortClients(ref, "uptime", false)
	want := ids(ref)

	for rot := 1; rot < 4; rot++ {
		clients := testClientList()
		rotated := append(clients[rot:], clients[:rot]...)
		sortClients(rotated, "uptime", false)
		for i, w := range want {
			if got := ids(rotated)[i]; got != w {
				t.Fatalf("rotation %d: [%d] = %s, want %s", rot, i, got, w)
			}
		}
	}
}

func TestClientsPage(t *testing.T) {
	tests := []struct {
		name                         string
		total, page, size            int
		wantStart, wantEnd, wantPage int
		wantSize                     int
	}{
		{"first page default", 45, 1, 20, 0, 20, 1, 20},
		{"middle page", 45, 2, 20, 20, 40, 2, 20},
		{"short last page", 45, 3, 20, 40, 45, 3, 20},
		{"page beyond end clamps to last", 45, 99, 20, 40, 45, 3, 20},
		{"page zero clamps to first", 45, 0, 20, 0, 20, 1, 20},
		{"negative size falls back to default", 45, 1, -5, 0, 20, 1, 20},
		{"oversize clamps to max", 1000, 1, 9999, 0, 500, 1, 500},
		{"empty list", 0, 5, 20, 0, 0, 1, 20},
		{"exact page boundary", 40, 2, 20, 20, 40, 2, 20},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, page, size := clientsPage(tt.total, tt.page, tt.size)
			if start != tt.wantStart || end != tt.wantEnd || page != tt.wantPage || size != tt.wantSize {
				t.Fatalf("clientsPage(%d, %d, %d) = (%d, %d, %d, %d), want (%d, %d, %d, %d)",
					tt.total, tt.page, tt.size, start, end, page, size,
					tt.wantStart, tt.wantEnd, tt.wantPage, tt.wantSize)
			}
		})
	}
}

func TestValidClientSortKey(t *testing.T) {
	for _, key := range []string{"id", "uptime", "bytes_tx", "msg_rcpts"} {
		if !validClientSortKey(key) {
			t.Errorf("validClientSortKey(%q) = false, want true", key)
		}
	}
	for _, key := range []string{"", "nope", "ID", "DROP TABLE"} {
		if validClientSortKey(key) {
			t.Errorf("validClientSortKey(%q) = true, want false", key)
		}
	}
}
