package historydb

import "testing"

func TestMapFloat64HistoryToSliceRange(t *testing.T) {
	h := NewMapFloat64History()
	h.Record(30.0, 3)
	h.Record(10.0, 1)
	h.Record(20.0, 2)

	got := h.ToSliceRange(15, 30)
	if len(got) != 2 {
		t.Fatalf("len = %d, want 2", len(got))
	}
	if got[0][0] != 20.0 || got[0][1] != 2.0 {
		t.Fatalf("first = %#v, want [20 2]", got[0])
	}
	if got[1][0] != 30.0 || got[1][1] != 3.0 {
		t.Fatalf("second = %#v, want [30 3]", got[1])
	}
}
