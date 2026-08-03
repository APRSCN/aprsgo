package uplink

import "testing"

func TestWindowRate(t *testing.T) {
	tests := []struct {
		name      string
		cur, prev uint64
		elapsed   float64
		want      float64
	}{
		{"average over a minute", 6000, 0, 60, 100},
		{"partial window", 150, 100, 20, 2.5},
		{"no traffic", 500, 500, 60, 0},
		{"counter went backwards", 10, 20, 60, 0},
		{"zero elapsed", 100, 0, 0, 0},
		{"negative elapsed", 100, 0, -1, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := windowRate(tt.cur, tt.prev, tt.elapsed); got != tt.want {
				t.Fatalf("windowRate(%d, %d, %v) = %v, want %v", tt.cur, tt.prev, tt.elapsed, got, tt.want)
			}
		})
	}
}
