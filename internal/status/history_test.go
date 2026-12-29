package status

import (
	"context"
	"encoding/json"
	"math"
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
)

func TestHistoryDisabled(t *testing.T) {
	q, err := (Query{}).Validated()
	if err != nil || slices.Contains(q.Sections, "history") || !slices.Contains(SupportedSections(), "history") {
		t.Fatalf("history should be supported but not a default: %v %v", q, err)
	}
	get := Native(t.Context(), nil, nil, "test", false)
	r, err := get(t.Context(), Node{}, Query{Sections: []string{"history"}})
	h := r.Sections.History
	if err != nil || h == nil || h.Enabled || h.Samples == nil || len(h.Samples) > 0 || len(r.Errors) > 0 {
		t.Fatalf("disabled history: %+v %v", h, err)
	}
}

func TestHistoryLifetime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h := &historyBuffer{}
		var calls int
		start := time.Now()
		read := func(context.Context) historyReading {
			calls++
			return historyReading{
				at: time.Now(), memory: &Memory{TotalBytes: 1000, AvailableBytes: uint64(calls)},
				times: &cpu.TimesStat{User: float64(calls), Idle: float64(calls * 3)},
			}
		}
		go h.run(ctx, read)
		synctest.Wait()
		initial := h.snapshot()
		if !initial.Enabled || initial.IntervalSeconds != 10 || initial.WindowSeconds != 300 ||
			len(initial.Samples) != 1 || initial.Samples[0].CPU != nil || initial.Samples[0].Missing["cpu"] != "warming_up" {
			t.Fatalf("first sample: %+v", initial)
		}
		// No MCP queries for longer than the retention period.
		time.Sleep(6*time.Minute + time.Second)
		synctest.Wait()
		rows := h.snapshot().Samples
		if len(rows) != 30 || calls != 37 || !rows[0].ObservedAt.Equal(start.Add(70*time.Second)) {
			t.Fatalf("rolling window: rows=%d, reads=%d", len(rows), calls)
		}
		for i, sample := range rows {
			if sample.CPU == nil || sample.CPU.UsagePercent != 25 || sample.CPU.SampleWindowMS != 10000 ||
				sample.Memory == nil || sample.Memory.AvailableBytes != uint64(i+8) || len(sample.Missing) > 0 ||
				sample.ObservedAt.Location() != time.UTC {
				t.Fatalf("sample %d: %+v", i, sample)
			}
		}
		if initial.Samples[0].Memory.AvailableBytes != 1 {
			t.Fatal("snapshot changed as the buffer rolled over")
		}
		cancel()
		synctest.Wait()
		time.Sleep(historyWindow)
		if samples := h.snapshot().Samples; len(samples) != 0 || calls != 37 {
			t.Fatalf("stopped sampler retained old data or continued reading: %d, %d", len(samples), calls)
		}
	})
}

func TestHistoryMissingAndRecovery(t *testing.T) {
	h := &historyBuffer{}
	now := time.Now()
	memory := &Memory{TotalBytes: 100, AvailableBytes: 0}
	var prev historyReading
	readings := []historyReading{
		{memory: memory},
		{},
		{times: &cpu.TimesStat{User: 1}},
		{times: &cpu.TimesStat{User: 2}},
		{times: &cpu.TimesStat{User: 1}, memory: memory},
		{times: &cpu.TimesStat{User: 1, Idle: 10}, memory: memory},
	}
	for i, r := range readings {
		r.at = now.Add(time.Duration(i-len(readings)+1) * historyInterval)
		h.record(prev, r)
		prev = r
	}
	rows := h.snapshot().Samples
	if rows[0].Missing["cpu"] != "unavailable" || rows[0].Memory == nil || rows[1].Missing["memory"] != "unavailable" ||
		rows[1].Missing["cpu"] != "unavailable" || rows[2].Missing["cpu"] != "warming_up" ||
		rows[3].Memory != nil || rows[3].CPU.UsagePercent != 100 || rows[4].Missing["cpu"] != "invalid_delta" ||
		rows[5].CPU.UsagePercent != 0 || len(rows[5].Missing) != 0 {
		t.Fatalf("missing metrics were confused with genuine zeroes: %+v", rows)
	}
}

func TestHistoryIndependentClocks(t *testing.T) {
	for _, tc := range []struct {
		elapsed, wall time.Duration
		wantGap       bool
	}{
		{10 * time.Second, -time.Minute, true},
		{10 * time.Second, 6 * time.Minute, true},
		{10 * time.Second, 8 * time.Second, true},
		{10 * time.Second, 12 * time.Second, true},
		{time.Minute, 10 * time.Second, true},
		{10 * time.Second, 10*time.Second + time.Millisecond, false},
		{11 * time.Second, 11 * time.Second, false},
	} {
		if historyGap(tc.elapsed, tc.wall) != tc.wantGap {
			t.Errorf("elapsed %v wall %v: expected gap %v", tc.elapsed, tc.wall, tc.wantGap)
		}
	}
}

func TestHistoryCPUCounters(t *testing.T) {
	at := time.Now()
	before := historyReading{at: at, times: &cpu.TimesStat{User: 1, Idle: 2}}
	for _, tc := range []struct {
		name   string
		times  cpu.TimesStat
		after  time.Duration
		reason string
	}{
		{"no progress", *before.times, historyInterval, "invalid_delta"},
		{"invalid counter", cpu.TimesStat{User: math.NaN(), Idle: 3}, historyInterval, "invalid_delta"},
		{"overflow", cpu.TimesStat{User: math.Inf(1), Idle: 3}, historyInterval, "invalid_delta"},
		{"clock reversal", cpu.TimesStat{User: 2, Idle: 3}, -time.Second, "gap"},
		{"suspend", cpu.TimesStat{User: 2, Idle: 3}, time.Minute, "gap"},
		{"idle reset", cpu.TimesStat{User: 5, Idle: 1}, historyInterval, "invalid_delta"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if c, reason := historyCPU(before, historyReading{at: at.Add(tc.after), times: &tc.times}); c != nil || reason != tc.reason {
				t.Fatalf("got %+v %s", c, reason)
			}
		})
	}
	// Busy grows by 4, idle + I/O wait grows by 6. Guest time is included in user.
	after := historyReading{at: at.Add(11 * time.Second), times: &cpu.TimesStat{User: 3, Guest: 1, System: 2, Idle: 5, Iowait: 3}}
	c, reason := historyCPU(before, after)
	if c == nil || c.UsagePercent != 40 || c.SampleWindowMS != 11000 || reason != "" {
		t.Fatalf("counter delta %+v %s", c, reason)
	}
}

func TestHistoryClockChangeAndConcurrentReaders(t *testing.T) {
	h := &historyBuffer{}
	at := time.Now().Add(-time.Minute)
	var readers sync.WaitGroup
	for range 4 {
		readers.Go(func() {
			for range 150 {
				if _, err := json.Marshal(h.snapshot()); err != nil {
					t.Error(err)
				}
			}
		})
	}
	var prev historyReading
	for i := range 80 {
		r := historyReading{at: at.Add(time.Duration(i) * time.Millisecond), times: &cpu.TimesStat{Idle: float64(i)}}
		h.record(prev, r)
		prev = r
	}
	readers.Wait()
	if len(h.snapshot().Samples) != historyLimit {
		t.Fatal("too many or too few rows when samples arrive close together")
	}
	h.record(prev, historyReading{at: at.Add(-time.Second), times: &cpu.TimesStat{Idle: 85}})
	if rows := h.snapshot().Samples; len(rows) != 1 || rows[0].Missing["cpu"] != "gap" {
		t.Fatalf("backwards clock: %+v", rows)
	}
}
