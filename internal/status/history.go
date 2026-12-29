//go:build linux || darwin || windows

package status

import (
	"context"
	"math"
	"runtime"
	"slices"
	"sync"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
)

const (
	historyInterval = 10 * time.Second
	historyWindow   = 5 * time.Minute
	historyLimit    = int(historyWindow / historyInterval)
)

// History is local to one running collector. No samples are persisted or
// advertised during discovery. The requesting peer cannot start a sampler.
type History struct {
	Enabled         bool            `json:"enabled" jsonschema:"Sampling is opt-in on the requested node. False means disabled, not zero usage."`
	IntervalSeconds int             `json:"interval_seconds" jsonschema:"Nominal interval. Use each sample's observed_at for its actual time."`
	WindowSeconds   int             `json:"window_seconds" jsonschema:"Maximum age. There is no data before the current monitoring session."`
	Samples         []HistorySample `json:"samples" jsonschema:"Oldest first. CPU is an interval average, memory a snapshot. An enabled sampler can be empty just after startup."`
}

type HistorySample struct {
	ObservedAt time.Time         `json:"observed_at"`
	CPU        *CPU              `json:"cpu,omitempty"`
	Memory     *Memory           `json:"memory,omitempty"`
	Missing    map[string]string `json:"missing,omitempty" jsonschema:"Reason per missing metric: warming_up, unavailable, gap or invalid_delta. Never count missing values as zero."`
}

type historyBuffer struct {
	mu   sync.Mutex
	rows []HistorySample
}

type historyReading struct {
	at     time.Time
	times  *cpu.TimesStat
	memory *Memory
}

func readHistory(ctx context.Context) historyReading {
	// Each sampler needs its own baseline. Percent(0) shares process-global
	// state and a timed Percent call would measure only a slice of each interval.
	values, err := cpu.TimesWithContext(ctx, false)
	var times *cpu.TimesStat
	if err == nil && len(values) == 1 {
		times = &values[0]
	}
	memory, _ := collectMemory(ctx)
	return historyReading{time.Now(), times, memory}
}

func (h *historyBuffer) run(ctx context.Context, read func(context.Context) historyReading) {
	ticker := time.NewTicker(historyInterval)
	defer ticker.Stop()
	var previous historyReading
	for ctx.Err() == nil {
		// Never hold the lock across OS calls or request a sample from a reader.
		current := read(ctx)
		if ctx.Err() != nil {
			return
		}
		h.record(previous, current)
		previous = current
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// The OS may pause the monotonic clock during sleep. Reject long or
// nonpositive intervals and clock corrections larger than a second.
func historyGap(elapsed, wall time.Duration) bool {
	return elapsed < time.Millisecond || elapsed > 2*historyInterval ||
		wall <= 0 || wall > 2*historyInterval || (wall-elapsed).Abs() > time.Second
}

func historyCPU(previous, current historyReading) (*CPU, string) {
	if current.times == nil {
		return nil, "unavailable"
	}
	if previous.times == nil {
		return nil, "warming_up"
	}
	// time.Time.UTC strips the monotonic reading, so these two durations
	// can differ even though they are computed from the same timestamps.
	elapsed := current.at.Sub(previous.at)
	wall := current.at.UTC().Sub(previous.at.UTC())
	if historyGap(elapsed, wall) {
		return nil, "gap"
	}
	// Match the live host CPU definition. Guest time is already included
	// in user/nice on Linux. Idle and I/O wait do not count as busy.
	busy := func(t *cpu.TimesStat) float64 {
		return t.User + t.Nice + t.System + t.Irq + t.Softirq + t.Steal
	}
	idle := func(t *cpu.TimesStat) float64 { return t.Idle + t.Iowait }
	work := busy(current.times) - busy(previous.times)
	rest := idle(current.times) - idle(previous.times)
	total := work + rest
	if work < 0 || rest < 0 || total <= 0 || math.IsNaN(total) || math.IsInf(total, 0) {
		return nil, "invalid_delta"
	}
	return &CPU{UsagePercent: work / total * 100, SampleWindowMS: elapsed.Milliseconds(), LogicalCPUs: runtime.NumCPU()}, ""
}

func (h *historyBuffer) record(previous, current historyReading) {
	usage, reason := historyCPU(previous, current)
	s := HistorySample{ObservedAt: current.at.UTC(), CPU: usage, Memory: current.memory}
	if usage == nil || s.Memory == nil {
		// Do not send OS error strings, file paths or other local details to peers.
		s.Missing = make(map[string]string)
		if usage == nil {
			s.Missing["cpu"] = reason
		}
		if s.Memory == nil {
			s.Missing["memory"] = "unavailable"
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.trim(s.ObservedAt)
	if len(h.rows) == historyLimit {
		h.rows = slices.Delete(h.rows, 0, 1)
	}
	h.rows = append(h.rows, s)
}

// Call with the lock held. A backwards clock step starts a new series.
// Expire by time even if a suspended or blocked sampler missed ticks.
func (h *historyBuffer) trim(now time.Time) {
	if len(h.rows) > 0 && now.Before(h.rows[len(h.rows)-1].ObservedAt) {
		h.rows = nil
		return
	}
	first := 0
	for first < len(h.rows) && now.Sub(h.rows[first].ObservedAt) >= historyWindow {
		first++
	}
	h.rows = slices.Delete(h.rows, 0, first)
}

func (h *historyBuffer) snapshot() *History {
	out := &History{
		Enabled: h != nil, IntervalSeconds: int(historyInterval / time.Second),
		WindowSeconds: int(historyWindow / time.Second), Samples: []HistorySample{},
	}
	if h != nil {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.trim(time.Now().UTC())
		out.Samples = append(out.Samples, h.rows...)
	}
	return out
}
