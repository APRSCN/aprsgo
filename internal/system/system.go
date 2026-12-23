package system

import (
	"context"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/APRSCN/aprsgo/internal/metrics"

	"github.com/APRSCN/aprsgo/internal/infra/logger"
	"github.com/APRSCN/aprsgo/internal/wait"
	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"github.com/shirou/gopsutil/v4/process"
)

// status publishes immutable samples to concurrent status readers.
var status atomic.Pointer[SystemStatus]

// Snapshot returns the latest system status (zero value until the daemon has
// published its first sample).
func Snapshot() SystemStatus {
	if p := status.Load(); p != nil {
		return *p
	}
	return SystemStatus{}
}

var memoryHistory = metrics.NewSeries(statsRetention, statsInterval)

var lifecycleMu sync.Mutex
var cancelDaemon context.CancelFunc
var daemonDone chan struct{}

const (
	statsRetention = 72 * time.Hour
	// statsInterval is the sampling period of the memory history series.
	statsInterval = 1 * time.Minute
	// staleWindow is the longest gap between samples still treated as normal
	// pacing; a longer one means the daemon was stalled or the process was
	// suspended, and the series records a gap for the time it could not see.
	staleWindow = 2 * statsInterval
)

// daemon samples system status until the service context is cancelled.
func daemon(ctx context.Context) {
	cpuModel := detectCPUModel(ctx, cpu.InfoWithContext)
	lastHistoryDBRecord := time.Now().Add(-1 * statsInterval)

	for ctx.Err() == nil {
		now := time.Now()
		var cpuPercent, memTotal, memUsed float64

		// Get CPU per cent (cpu.Percent blocks for the sample interval, so this
		// loop is naturally paced; back off on error to avoid a tight spin).
		for ctx.Err() == nil {
			percent, err := cpu.PercentWithContext(ctx, time.Second, false)
			if err != nil || len(percent) == 0 {
				if !wait.SleepOrStop(ctx.Done(), time.Second) {
					return
				}
				continue
			}
			cpuPercent = percent[0]
			break
		}

		if ctx.Err() != nil {
			return
		}
		for ctx.Err() == nil {
			memInfo, err := mem.VirtualMemoryWithContext(ctx)
			if err != nil {
				if !wait.SleepOrStop(ctx.Done(), time.Second) {
					return
				}
				continue
			}
			memTotal = float64(memInfo.Total) / 1024 / 1024
			memUsed = float64(memInfo.Used) / 1024 / 1024
			break
		}

		if ctx.Err() != nil {
			return
		}
		p, err := process.NewProcessWithContext(ctx, int32(os.Getpid()))
		if err != nil {
			if !wait.SleepOrStop(ctx.Done(), time.Second) {
				return
			}
			continue
		}
		memInfo, err := p.MemoryInfoWithContext(ctx)
		if err != nil {
			if !wait.SleepOrStop(ctx.Done(), time.Second) {
				return
			}
			continue
		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)

		snap := SystemStatus{
			Model:   cpuModel,
			Percent: cpuPercent,
			Memory: Memory{
				Total:             memTotal,
				Used:              memUsed,
				Self:              float64(memInfo.RSS) / 1024 / 1024,
				TotalAllocated:    float64(m.TotalAlloc) / 1024 / 1024,
				CurrentAllocated:  float64(m.Alloc) / 1024 / 1024,
				Malloc:            m.Mallocs,
				Free:              m.Frees,
				Heap:              float64(m.HeapAlloc) / 1024 / 1024,
				NumGC:             m.NumGC,
				PauseTotalSec:     float64(m.PauseTotalNs) / 1e9,
				LastGC:            time.UnixMicro(int64(m.LastGC / 1e3)),
				LastPauseTotalSec: float64(m.PauseNs[(m.NumGC+255)%256]) / 1e9,
				NextGC:            float64(m.NextGC) / 1024 / 1024,
				Lookups:           m.Lookups,
			},
		}
		status.Store(&snap)

		if since := now.Sub(lastHistoryDBRecord); since >= statsInterval {
			if since > staleWindow {
				// Mark a missed sampling interval instead of interpolating it.
				memoryHistory.RecordGap()
			} else {
				memoryHistory.Record(snap.Memory.Self)
			}

			lastHistoryDBRecord = time.Now()
		}
	}
}

// Init starts the system sampler once.
func Init() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	if cancelDaemon != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancelDaemon = cancel
	daemonDone = make(chan struct{})
	go func(done chan struct{}) { defer close(done); daemon(ctx) }(daemonDone)
	logger.L.Debug("System daemon initialised")
}

// Stop cancels sampling and waits for the worker to exit.
func Stop() {
	lifecycleMu.Lock()
	defer lifecycleMu.Unlock()
	if cancelDaemon == nil {
		return
	}
	cancelDaemon()
	<-daemonDone
	cancelDaemon, daemonDone = nil, nil
}

// MemoryHistory returns memory samples in the requested time range.
func MemoryHistory(from, to float64) [][2]any { return memoryHistory.ToSliceRange(from, to) }
