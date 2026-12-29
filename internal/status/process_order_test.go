package status

import (
	"errors"
	"testing"
	"time"
)

func TestProcessOptions(t *testing.T) {
	zero, small, maxRows, tooMany := uint32(0), uint32(3), uint32(100), uint32(101)
	processes := []string{"processes"}
	for _, q := range []Query{
		{ProcessSort: "cpu"},
		{Sections: []string{"memory"}, ProcessLimit: &small},
		{Sections: processes, ProcessSort: "rss"},
		{Sections: processes, ProcessLimit: &zero},
		{Sections: processes, ProcessLimit: &tooMany},
	} {
		var errCode *Failure
		if _, err := q.Validated(); !errors.As(err, &errCode) || errCode.Code != "INVALID_ARGUMENT" {
			t.Fatalf("accepted invalid query: %+v %v", q, err)
		}
	}
	for _, q := range []Query{
		{Sections: processes, ProcessLimit: &maxRows},
		{Sections: processes, ProcessSort: "cpu"},
		{Sections: []string{"cpu", "processes"}, ProcessSort: "memory", ProcessLimit: &small},
	} {
		if _, err := q.Validated(); err != nil {
			t.Fatal(err)
		}
	}
}

// The largest resident set is outside the old CPU top 100. Truncating before
// sorting would silently lose it even if the caller asks for a single row.
func TestResidentSetOrderBeforeLimit(t *testing.T) {
	now := time.Now()
	n := processLimit + 3
	first, second := make([]processSample, n), make([]processSample, n)
	for i := range first {
		pid := int32(i + 1)
		first[i] = processSample{pid: pid, takenAt: now}
		rss := uint64(i)
		second[i] = processSample{pid: pid, takenAt: now.Add(time.Second), cpu: float64(n - i), rss: &rss}
	}
	byCPU := summarizeProcesses(first, second, 0, Query{})
	if byCPU.SortedBy != "cpu" || len(byCPU.Items) != 100 || byCPU.Items[0].PID != 1 || byCPU.Items[99].PID != 100 {
		t.Fatalf("default CPU order changed")
	}
	limit := uint32(3)
	byMemory := summarizeProcesses(first, second, 2, Query{ProcessLimit: &limit, ProcessSort: "memory"})
	if byMemory.SortedBy != "memory" || byMemory.Total != n || byMemory.Skipped != 2 || !byMemory.Truncated || len(byMemory.Items) != 3 {
		t.Fatalf("wrong metadata: %+v", byMemory)
	}
	for i, p := range byMemory.Items {
		if int(p.PID) != n-i || p.CPUPercent == nil || *p.ResidentBytes != uint64(n-i-1) {
			t.Fatalf("rank %d: %+v", i+1, p)
		}
	}
}

func TestResidentSetTiesAndMissing(t *testing.T) {
	zero, size := uint64(0), uint64(999)
	samples := []processSample{{pid: 1}, {pid: 4, rss: &zero}, {pid: 3, rss: &size}, {pid: 2, rss: &size}}
	list := summarizeProcesses(nil, samples, 0, Query{ProcessSort: "memory"})
	if list.Truncated || len(list.Items) != 4 {
		t.Fatalf("unexpected truncation: %+v", list)
	}
	for i, want := range []int32{2, 3, 4, 1} {
		if list.Items[i].PID != want {
			t.Fatalf("order: %+v", list.Items)
		}
	}
}
