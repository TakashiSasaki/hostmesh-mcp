package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/TakashiSasaki/hostmesh-mcp/internal/status"
)

type overviewBackend struct {
	hosts []status.Host
	get   func(context.Context, status.Query) (status.Result, error)
}

func (f *overviewBackend) List() []status.Host { return f.hosts }
func (f *overviewBackend) Get(ctx context.Context, q status.Query) (status.Result, error) {
	return f.get(ctx, q)
}

func connectedHosts(count int) []status.Host {
	hosts := make([]status.Host, count)
	for i := range hosts {
		id := fmt.Sprintf("node-%03d", i)
		hosts[i] = status.Host{Node: status.Node{ID: id, Hostname: id, OS: "linux"}, Connection: "connected", IsLocal: i == 0}
	}
	return hosts
}

func testOverviewResult(id string) status.Result {
	return status.Result{
		Node: status.Node{ID: id}, ObservedAt: time.Now().UTC(), Route: status.Route{Kind: "direct"},
		Sections: status.Sections{
			System: &status.System{ServerVersion: "test"},
			CPU:    &status.CPU{},
			Memory: &status.Memory{TotalBytes: 3, AvailableBytes: 1},
			Filesystems: []status.Filesystem{
				{Path: "/empty"},
				{Path: "/small", TotalBytes: 100, AvailableBytes: 3},
				{Path: "/large", TotalBytes: 1000, AvailableBytes: 20},
			},
		},
	}
}

func checkFailure(t *testing.T, err error, code string) {
	t.Helper()
	var f *status.Failure
	if !errors.As(err, &f) || f.Code != code {
		t.Fatalf("want %s, got %v", code, err)
	}
}

func TestOverviewSelection(t *testing.T) {
	b := &overviewBackend{hosts: connectedHosts(3)}
	b.hosts[1].Hostname = "builder"
	b.hosts[2].Hostname = "builder"
	b.hosts[2].Addresses = []string{"192.0.2.12"}
	o := &overview{backend: b, timeout: time.Second}
	for _, tc := range []struct {
		req  overviewRequest
		code string
	}{
		{overviewRequest{Targets: []status.Target{}}, "INVALID_ARGUMENT"},
		{overviewRequest{Targets: []status.Target{{}}}, "INVALID_ARGUMENT"},
		{overviewRequest{Targets: []status.Target{{Hostname: "builder"}}}, "AMBIGUOUS_HOST"},
		{overviewRequest{Targets: []status.Target{{Hostname: "node-000"}, {ID: "missing"}}}, "HOST_NOT_FOUND"},
		{overviewRequest{Targets: []status.Target{{Hostname: "node-000"}, {ID: "node-000"}}}, "INVALID_ARGUMENT"},
		{overviewRequest{Targets: make([]status.Target, 101)}, "INVALID_ARGUMENT"},
		{overviewRequest{Sections: []string{}}, "INVALID_ARGUMENT"},
		{overviewRequest{Sections: []string{"memory", "memory"}}, "INVALID_ARGUMENT"},
		{overviewRequest{Sections: []string{"cpu", "processes"}}, "INVALID_ARGUMENT"},
		{overviewRequest{Top: &overviewTop{By: "memory", Count: 0}}, "INVALID_ARGUMENT"},
		{overviewRequest{Top: &overviewTop{By: "memory", Count: 101}}, "INVALID_ARGUMENT"},
		{overviewRequest{Top: &overviewTop{By: "system", Count: 2}}, "INVALID_ARGUMENT"},
		{overviewRequest{Top: &overviewTop{By: "cpu", Count: 2}, Sections: []string{"memory"}}, "INVALID_ARGUMENT"},
	} {
		// No backend calls are allowed before the entire request is validated.
		_, err := o.run(t.Context(), tc.req)
		checkFailure(t, err, tc.code)
	}
	b.get = func(_ context.Context, q status.Query) (status.Result, error) {
		if !slices.Equal(q.Sections, []string{"memory"}) || q.Target.Hostname != "" || q.Target.IP != "" {
			t.Errorf("unexpected backend request: %+v", q)
		}
		return testOverviewResult(q.Target.ID), nil
	}
	r, err := o.run(t.Context(), overviewRequest{Targets: []status.Target{{Hostname: "BUILDER", IP: "192.0.2.12"}, {ID: "node-000"}}, Sections: []string{"memory"}})
	if err != nil || len(r.Hosts) != 2 || r.Hosts[0].ID != "node-002" || r.Hosts[1].ID != "node-000" || r.Summary.OK != 2 {
		t.Fatalf("selection: %+v, %v", r, err)
	}
	if h := r.Hosts[0]; h.CPUPercent != nil || h.UptimeSeconds != nil || h.LeastFreeFilesystem != nil || h.Memory == nil || h.Memory.Percent != 33.33 {
		t.Fatalf("unexpected metrics: %+v", h)
	}
	b.hosts = connectedHosts(101)
	_, err = o.run(t.Context(), overviewRequest{})
	checkFailure(t, err, "INVALID_ARGUMENT")
	b.hosts[100].Connection = "disconnected"
	r, err = o.run(t.Context(), overviewRequest{ConnectedOnly: true, Sections: []string{"memory"}})
	if err != nil || r.Summary.OK != 100 || r.Summary.Skipped != 1 || r.Summary.Total != 100 {
		t.Fatalf("connected-only filter: %+v, %v", r.Summary, err)
	}
	b.hosts[100].Connection = "connected"
	r, err = o.run(t.Context(), overviewRequest{Targets: []status.Target{{ID: "node-100"}}, Sections: []string{"memory"}})
	if err != nil || r.Summary.OK != 1 {
		t.Fatalf("narrowing a large directory: %+v %v", r, err)
	}
}

func TestOverviewMixedResults(t *testing.T) {
	b := &overviewBackend{hosts: connectedHosts(7)}
	seen := time.Now().UTC()
	b.hosts[2].Connection = "disconnected"
	b.hosts[2].LastSeenAt = &seen
	b.hosts[3].Connection = "unknown"
	b.get = func(_ context.Context, q status.Query) (status.Result, error) {
		r := testOverviewResult(q.Target.ID)
		switch q.Target.ID {
		case "node-000":
			r.Route.Kind = "local"
		case "node-001":
			r.Errors = map[string]string{"filesystems:/private": "secret", "system:kernel": "failed"}
			r.Sections.CPU = nil
			r.Route = status.Route{Kind: "relay", RelayID: "node-004"}
		case "node-004":
			return status.Result{}, status.Error("BUSY", "limited")
		case "node-005":
			return status.Result{}, context.DeadlineExceeded
		case "node-006":
			r.Node.ID = "another-node"
		default:
			t.Error("queried host without a route")
		}
		return r, nil
	}
	o := &overview{backend: b, timeout: time.Second}
	r, err := o.run(t.Context(), overviewRequest{})
	if err != nil || r.Summary.Total != 7 || r.Summary.OK != 1 || r.Summary.Partial != 1 || r.Summary.Unreachable != 2 || r.Summary.Failed != 3 {
		t.Fatalf("overview: %+v, %v", r, err)
	}
	h := r.Hosts[0]
	if h.CPUPercent == nil || *h.CPUPercent != 0 || h.UptimeSeconds == nil || *h.UptimeSeconds != 0 || h.LeastFreeFilesystem.Path != "/large" || h.LeastFreeFilesystem.Percent != 2 {
		t.Fatalf("zero metrics or least-free ratio lost: %+v", h)
	}
	h = r.Hosts[1]
	if !slices.Equal(h.FailedSections, []string{"system", "cpu", "filesystems"}) || h.Memory == nil || h.Route.RelayID != "node-004" || h.CPUPercent != nil {
		t.Fatalf("partial sample: %+v", h)
	}
	if r.Hosts[2].LastSeenAt != &seen || r.Hosts[3].ObservedAt != nil || r.Hosts[4].ErrorCode != "BUSY" || r.Hosts[5].ErrorCode != "DEADLINE_EXCEEDED" || r.Hosts[6].ErrorCode != "INVALID_RESPONSE" {
		t.Fatalf("failed or mismatched response: %+v", r.Hosts)
	}
	raw, err := json.Marshal(r)
	if err != nil || strings.Contains(string(raw), "private") || strings.Contains(string(raw), "secret") {
		t.Fatalf("overview should omit raw section errors: %s %v", raw, err)
	}
}

func TestOverviewInvalidSamplesAreNotRanked(t *testing.T) {
	h := connectedHosts(1)[0]
	sections := []string{"system", "cpu", "memory", "filesystems"}
	r := testOverviewResult(h.ID)
	r.Sections.System.ServerVersion = ""
	r.Sections.CPU.UsagePercent = 101
	r.Sections.Memory.AvailableBytes = r.Sections.Memory.TotalBytes + 1
	r.Sections.Filesystems = []status.Filesystem{
		{Path: "/unknown"},
		{TotalBytes: 100, AvailableBytes: 101},
		{Path: strings.Repeat("x", 4097), TotalBytes: 100},
	}
	row := overviewRow(h, sections, r, nil)
	if row.Status != "partial" || !slices.Equal(row.FailedSections, sections) || row.CPUPercent != nil || row.Memory != nil || row.LeastFreeFilesystem != nil {
		t.Fatalf("invalid values counted as metrics: %+v", row)
	}
	for _, by := range sections[1:] {
		top := overviewTop{By: by, Count: 1}
		rows := top.rank([]overviewHost{row})
		if len(rows) != 1 || rows[0].Rank != 0 {
			t.Fatalf("%s: invalid value ranked or hidden: %+v", by, rows)
		}
	}
}

func TestOverviewTopKeepsExceptions(t *testing.T) {
	b := &overviewBackend{hosts: connectedHosts(6)}
	b.hosts[4].Connection = "disconnected"
	b.get = func(ctx context.Context, q status.Query) (status.Result, error) {
		r := testOverviewResult(q.Target.ID)
		switch q.Target.ID {
		case "node-000":
			r.Sections.CPU.UsagePercent = 90
		case "node-001":
			r.Sections.Memory = &status.Memory{TotalBytes: 100, AvailableBytes: 2}
		case "node-002":
			r.Sections.Filesystems = []status.Filesystem{{TotalBytes: 1000, AvailableBytes: 10}}
		case "node-003":
			r.Sections.CPU = nil
			r.Sections.Memory = &status.Memory{TotalBytes: 100, AvailableBytes: 0}
		case "node-005":
			return status.Result{}, status.Error("BUSY", "limited")
		}
		return r, nil
	}
	o := &overview{backend: b, timeout: time.Second}
	for _, tc := range []struct {
		by    string
		count int
		want  []string
	}{
		{"cpu", 1, []string{"node-000"}},
		{"filesystems", 1, []string{"node-002"}},
		{"memory", 2, []string{"node-003", "node-001"}},
		{"cpu", 5, []string{"node-000", "node-001", "node-002"}},
	} {
		r, err := o.run(t.Context(), overviewRequest{Top: &overviewTop{By: tc.by, Count: tc.count}})
		if err != nil || r.Summary.OK != 3 || r.Summary.Partial != 1 || r.Summary.Failed != 1 || r.Summary.Unreachable != 1 || len(r.Hosts)+r.Summary.Omitted != 6 {
			t.Fatalf("%s: %+v %v", tc.by, r, err)
		}
		var ranked []string
		problems := map[string]int{}
		for i, h := range r.Hosts {
			if h.Rank != 0 {
				if h.Rank != i+1 {
					t.Fatalf("non-contiguous ranking: %+v", r.Hosts)
				}
				ranked = append(ranked, h.ID)
			} else if h.Status == "ok" {
				t.Fatalf("extra successful row: %+v", h)
			}
			if h.Status != "ok" {
				problems[h.ID]++
			}
		}
		if !slices.Equal(ranked, tc.want) || problems["node-003"] != 1 || problems["node-004"] != 1 || problems["node-005"] != 1 {
			t.Fatalf("%s: wrong ranking or missing exceptions: %+v", tc.by, r)
		}
	}
}

func TestOverviewBoundedParallelism(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &overviewBackend{hosts: connectedHosts(100)}
		var active, maximum atomic.Int32
		b.get = func(ctx context.Context, q status.Query) (status.Result, error) {
			n := active.Add(1)
			defer active.Add(-1)
			for m := maximum.Load(); n > m && !maximum.CompareAndSwap(m, n); m = maximum.Load() {
			}
			time.Sleep(time.Second)
			return testOverviewResult(q.Target.ID), ctx.Err()
		}
		o := &overview{backend: b, timeout: OverviewTimeout}
		r, err := o.run(t.Context(), overviewRequest{})
		if err != nil || r.Summary.OK != 100 || r.Summary.ElapsedMS != 13000 || maximum.Load() != 8 || active.Load() != 0 {
			t.Fatalf("100 hosts: %+v active=%d peak=%d err=%v", r.Summary, active.Load(), maximum.Load(), err)
		}
	})
}

func TestOverviewTimeoutAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &overviewBackend{hosts: connectedHosts(2)}
		release := make(chan struct{})
		b.get = func(ctx context.Context, q status.Query) (status.Result, error) {
			if q.Target.ID == "node-001" {
				<-release // Simulate a filesystem syscall that ignores context.
			}
			return testOverviewResult(q.Target.ID), ctx.Err()
		}
		o := &overview{backend: b, timeout: time.Second}
		r, err := o.run(t.Context(), overviewRequest{})
		if err != nil || r.Summary.OK != 1 || r.Hosts[1].ErrorCode != "DEADLINE_EXCEEDED" || r.Summary.ElapsedMS != 1000 {
			t.Fatalf("partial timeout: %+v, %v", r, err)
		}
		r, err = o.run(t.Context(), overviewRequest{})
		if err != nil || r.Summary.OK != 1 || r.Hosts[1].ErrorCode != "BUSY" || r.Summary.ElapsedMS != 0 {
			t.Fatalf("one stuck collector blocked other hosts: %+v, %v", r, err)
		}
		close(release)
		synctest.Wait()
		r, err = o.run(t.Context(), overviewRequest{})
		if err != nil || r.Summary.OK != 2 {
			t.Fatalf("after timeout: %+v %v", r, err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		b.get = func(ctx context.Context, q status.Query) (status.Result, error) {
			<-ctx.Done()
			return status.Result{}, ctx.Err()
		}
		time.AfterFunc(10*time.Millisecond, cancel)
		_, err = o.run(ctx, overviewRequest{})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected client cancellation, got %v", err)
		}
	})
}

func TestOverviewConcurrentCalls(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &overviewBackend{hosts: connectedHosts(10)}
		release := make(chan struct{})
		b.get = func(ctx context.Context, q status.Query) (status.Result, error) {
			<-release
			return testOverviewResult(q.Target.ID), ctx.Err()
		}
		o := &overview{backend: b, timeout: time.Second}
		done := make(chan overviewResult, 1)
		go func() {
			r, err := o.run(t.Context(), overviewRequest{})
			if err != nil {
				t.Error(err)
			}
			done <- r
		}()
		synctest.Wait()
		_, err := o.run(t.Context(), overviewRequest{})
		checkFailure(t, err, "BUSY")
		r := <-done
		if r.Summary.Failed != 10 {
			t.Fatalf("all pending and queued calls should time out: %+v", r.Summary)
		}
		r, err = o.run(t.Context(), overviewRequest{})
		if err != nil || r.Summary.Failed != 10 || r.Summary.ElapsedMS != 0 {
			t.Fatalf("more calls launched with all slots full: %+v %v", r.Summary, err)
		}
		close(release)
		synctest.Wait()
		r, err = o.run(t.Context(), overviewRequest{})
		if err != nil || r.Summary.OK != 10 {
			t.Fatalf("waiting calls did not recover: %+v %v", r.Summary, err)
		}
	})
}
