package system

import (
	"context"
	"fmt"
	"time"

	"github.com/APRSCN/aprsgo/internal/wait"
	"github.com/shirou/gopsutil/v4/cpu"
)

// Hardware identity is sampled at daemon startup, never during an HTTP request.
func detectCPUModel(ctx context.Context, read func(context.Context) ([]cpu.InfoStat, error)) string {
	for attempt := 0; attempt < 3 && ctx.Err() == nil; attempt++ {
		info, err := read(ctx)
		if err == nil && len(info) > 0 && info[0].ModelName != "" {
			var cores int32
			for _, item := range info {
				cores += item.Cores
			}
			if cores > 1 {
				return fmt.Sprintf("%d x %s", cores, info[0].ModelName)
			}
			return info[0].ModelName
		}
		if attempt < 2 && !wait.SleepOrStop(ctx.Done(), 50*time.Millisecond) {
			break
		}
	}
	return ""
}
