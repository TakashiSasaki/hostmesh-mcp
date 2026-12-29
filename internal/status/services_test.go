package status

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestServiceAllowlist(t *testing.T) {
	valid := []string{}
	for i := range maxServices {
		valid = append(valid, fmt.Sprintf("job-%d.service", i))
	}
	if err := ValidateServices(valid); err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]string{
		{""}, {"*.service"}, {"-p.service"}, {"../job.service"}, {"job.service\n"}, {"x\x00.service"},
		{"a&&b.service"}, {"a.service", "a.service"}, {strings.Repeat("x", 256) + ".service"},
		append(slices.Clone(valid), "extra.service"),
	} {
		if err := ValidateServices(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if runtime.GOOS == "linux" && ValidateServices([]string{"dbus"}) == nil {
		t.Fatal("unit suffix required")
	}
	if runtime.GOOS == "windows" && ValidateServices([]string{"EventLog", "eventlog"}) == nil {
		t.Fatal("duplicate names accepted")
	}
}

func TestServiceMonitoringDisabledAndBusy(t *testing.T) {
	req := Query{Sections: []string{"services"}}
	collector := Native(t.Context(), nil, nil, "test", false)
	r, err := collector(t.Context(), Node{}, req)
	s := r.Sections.Services
	if err != nil || s == nil || s.Configured || s.Manager != serviceManager || s.Items == nil || len(s.Items) != 0 || len(r.Errors) != 0 {
		t.Fatalf("disabled result: %+v, %v", s, err)
	}
	if q, err := (Query{}).Validated(); err != nil || slices.Contains(q.Sections, "services") {
		t.Fatal("services must be explicitly requested")
	}
	monitor := serviceMonitor{names: []string{"job.service"}}
	monitor.mu.Lock()
	defer monitor.mu.Unlock()
	if _, err := monitor.collect(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "busy") {
		t.Fatalf("concurrent query: %v", err)
	}
}
