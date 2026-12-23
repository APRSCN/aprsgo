package system

import (
	"context"
	"errors"
	"testing"

	"github.com/shirou/gopsutil/v4/cpu"
)

func TestProcessorProbeUsesAllCoreRecords(t *testing.T) {
	got := detectCPUModel(context.Background(), func(context.Context) ([]cpu.InfoStat, error) {
		return []cpu.InfoStat{{ModelName: "Example CPU", Cores: 2}, {ModelName: "Example CPU", Cores: 2}}, nil
	})
	if got != "4 x Example CPU" {
		t.Fatal(got)
	}
}

func TestProcessorProbeCancellationStopsRetries(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	got := detectCPUModel(ctx, func(context.Context) ([]cpu.InfoStat, error) {
		calls++
		cancel()
		return nil, errors.New("unavailable")
	})
	if got != "" || calls != 1 {
		t.Fatal(got, calls)
	}
}
